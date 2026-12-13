package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// DynamoDB stores players in one table with partition key "pk" and sort key
// "sk": the profile at (PLAYER#<id>, PROFILE), each refresh token at
// (PLAYER#<id>, REFRESH#<token id>), and each link at (PLAYER#<id>,
// LINK#<provider>) with its lookup at (<PROVIDER>#<subject>, LINK).
type DynamoDB struct {
	client *dynamodb.Client
	table  string
}

// NewDynamoDB returns a DynamoDB store for table.
func NewDynamoDB(client *dynamodb.Client, table string) *DynamoDB {
	return &DynamoDB{client: client, table: table}
}

const (
	skProfile     = "PROFILE"
	refreshPrefix = "REFRESH#"
	linkPrefix    = "LINK#"
	skLookup      = "LINK"
	timeLayout    = time.RFC3339
)

func playerPK(id string) string { return "PLAYER#" + id }

// lookupPK is the partition of a provider account's lookup, such as
// GOOGLE#<sub>. Player IDs start with "p_", so no lookup shares a partition
// with a player.
func lookupPK(provider, subject string) string { return strings.ToUpper(provider) + "#" + subject }

func str(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }

func key(pk, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{"pk": str(pk), "sk": str(sk)}
}

// CreatePlayer implements Store with a transaction so the profile and first
// refresh token are written together.
func (d *DynamoDB) CreatePlayer(ctx context.Context, p Player, r RefreshRecord) error {
	profile := key(playerPK(p.ID), skProfile)
	profile["display_name"] = str(p.DisplayName)
	profile["created_at"] = str(p.CreatedAt.UTC().Format(timeLayout))
	profile["status"] = str(p.Status)

	token := refreshItem(r)

	_, err := d.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			{Put: &types.Put{TableName: aws.String(d.table), Item: profile, ConditionExpression: aws.String("attribute_not_exists(pk)")}},
			{Put: &types.Put{TableName: aws.String(d.table), Item: token, ConditionExpression: aws.String("attribute_not_exists(pk)")}},
		},
	})
	var canceled *types.TransactionCanceledException
	if errors.As(err, &canceled) {
		for _, reason := range canceled.CancellationReasons {
			if aws.ToString(reason.Code) == "ConditionalCheckFailed" {
				return ErrExists
			}
		}
	}
	return err
}

// LoadPlayer implements Store.
func (d *DynamoDB) LoadPlayer(ctx context.Context, playerID string) (Player, error) {
	out, err := d.client.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(d.table), Key: key(playerPK(playerID), skProfile)})
	if err != nil {
		return Player{}, err
	}
	if out.Item == nil {
		return Player{}, ErrNotFound
	}
	created, err := parseTime(out.Item["created_at"])
	if err != nil {
		return Player{}, err
	}
	return Player{
		ID:          playerID,
		DisplayName: readString(out.Item["display_name"]),
		CreatedAt:   created,
		Status:      readString(out.Item["status"]),
	}, nil
}

// LoadRefreshToken implements Store.
func (d *DynamoDB) LoadRefreshToken(ctx context.Context, playerID, tokenID string) (RefreshRecord, error) {
	out, err := d.client.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(d.table), Key: key(playerPK(playerID), refreshPrefix+tokenID)})
	if err != nil {
		return RefreshRecord{}, err
	}
	if out.Item == nil {
		return RefreshRecord{}, ErrNotFound
	}
	created, err := parseTime(out.Item["created_at"])
	if err != nil {
		return RefreshRecord{}, err
	}
	used, err := parseTime(out.Item["last_used_at"])
	if err != nil {
		return RefreshRecord{}, err
	}
	rec := RefreshRecord{
		PlayerID:   playerID,
		TokenID:    tokenID,
		SecretHash: readString(out.Item["secret_hash"]),
		CreatedAt:  created,
		LastUsedAt: used,
	}
	if v, ok := out.Item["expires_at"]; ok {
		if rec.ExpiresAt, err = parseTime(v); err != nil {
			return RefreshRecord{}, err
		}
	}
	return rec, nil
}

// MarkRefreshTokenUsed implements Store.
func (d *DynamoDB) MarkRefreshTokenUsed(ctx context.Context, playerID, tokenID string, at, expiresAt time.Time) error {
	update := "SET last_used_at = :t"
	values := map[string]types.AttributeValue{":t": str(at.UTC().Format(timeLayout))}
	if !expiresAt.IsZero() {
		update += ", expires_at = :e"
		values[":e"] = str(expiresAt.UTC().Format(timeLayout))
	}
	_, err := d.client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(d.table),
		Key:                       key(playerPK(playerID), refreshPrefix+tokenID),
		UpdateExpression:          aws.String(update),
		ConditionExpression:       aws.String("attribute_exists(pk)"),
		ExpressionAttributeValues: values,
	})
	return conditionToNotFound(err)
}

func refreshItem(r RefreshRecord) map[string]types.AttributeValue {
	item := key(playerPK(r.PlayerID), refreshPrefix+r.TokenID)
	item["secret_hash"] = str(r.SecretHash)
	item["created_at"] = str(r.CreatedAt.UTC().Format(timeLayout))
	item["last_used_at"] = str(r.LastUsedAt.UTC().Format(timeLayout))
	if !r.ExpiresAt.IsZero() {
		item["expires_at"] = str(r.ExpiresAt.UTC().Format(timeLayout))
	}
	return item
}

// profileExists is a transaction step that fails unless the player exists.
func (d *DynamoDB) profileExists(playerID string) types.TransactWriteItem {
	return types.TransactWriteItem{ConditionCheck: &types.ConditionCheck{
		TableName:           aws.String(d.table),
		Key:                 key(playerPK(playerID), skProfile),
		ConditionExpression: aws.String("attribute_exists(pk)"),
	}}
}

// AddRefreshToken implements Store.
func (d *DynamoDB) AddRefreshToken(ctx context.Context, r RefreshRecord) error {
	_, err := d.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			d.profileExists(r.PlayerID),
			{Put: &types.Put{TableName: aws.String(d.table), Item: refreshItem(r), ConditionExpression: aws.String("attribute_not_exists(pk)")}},
		},
	})
	switch failedStep(err) {
	case -1:
		return err
	case 0:
		return ErrNotFound
	default:
		return ErrExists
	}
}

// SetDisplayName implements Store.
func (d *DynamoDB) SetDisplayName(ctx context.Context, playerID, name string) error {
	_, err := d.client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(d.table),
		Key:                       key(playerPK(playerID), skProfile),
		UpdateExpression:          aws.String("SET display_name = :n"),
		ConditionExpression:       aws.String("attribute_exists(pk)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":n": str(name)},
	})
	return conditionToNotFound(err)
}

// DeletePlayer implements Store. It deletes the lookups of the player's links
// first, then every item in the player's partition, retrying items DynamoDB
// reports as unprocessed. If it fails part-way, calling it again finishes.
func (d *DynamoDB) DeletePlayer(ctx context.Context, playerID string) error {
	var keys []map[string]types.AttributeValue
	p := dynamodb.NewQueryPaginator(d.client, &dynamodb.QueryInput{
		TableName:                 aws.String(d.table),
		KeyConditionExpression:    aws.String("pk = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": str(playerPK(playerID))},
		ProjectionExpression:      aws.String("pk, sk, subject"),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, item := range page.Items {
			if provider, ok := strings.CutPrefix(readString(item["sk"]), linkPrefix); ok {
				if err := d.DeleteStaleLink(ctx, provider, readString(item["subject"]), playerID); err != nil {
					return err
				}
			}
			keys = append(keys, map[string]types.AttributeValue{"pk": item["pk"], "sk": item["sk"]})
		}
	}
	for start := 0; start < len(keys); start += 25 {
		end := min(start+25, len(keys))
		var reqs []types.WriteRequest
		for _, k := range keys[start:end] {
			reqs = append(reqs, types.WriteRequest{DeleteRequest: &types.DeleteRequest{Key: k}})
		}
		pending := map[string][]types.WriteRequest{d.table: reqs}
		for attempt := 0; len(pending[d.table]) > 0; attempt++ {
			if attempt == 5 {
				return fmt.Errorf("store: %d deletes still unprocessed", len(pending[d.table]))
			}
			if attempt > 0 {
				time.Sleep(time.Duration(attempt) * 100 * time.Millisecond)
			}
			out, err := d.client.BatchWriteItem(ctx, &dynamodb.BatchWriteItemInput{RequestItems: pending})
			if err != nil {
				return err
			}
			pending = out.UnprocessedItems
		}
	}
	return nil
}

// LoadLinks implements Store.
func (d *DynamoDB) LoadLinks(ctx context.Context, playerID string) ([]Link, error) {
	out, err := d.client.Query(ctx, &dynamodb.QueryInput{
		TableName:              aws.String(d.table),
		KeyConditionExpression: aws.String("pk = :pk AND begins_with(sk, :link)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk":   str(playerPK(playerID)),
			":link": str(linkPrefix),
		},
	})
	if err != nil {
		return nil, err
	}
	var links []Link
	for _, item := range out.Items {
		linked, err := parseTime(item["linked_at"])
		if err != nil {
			return nil, err
		}
		links = append(links, Link{
			PlayerID: playerID,
			Provider: strings.TrimPrefix(readString(item["sk"]), linkPrefix),
			Subject:  readString(item["subject"]),
			LinkedAt: linked,
		})
	}
	return links, nil
}

// LoadLinkedPlayer implements Store.
func (d *DynamoDB) LoadLinkedPlayer(ctx context.Context, provider, subject string) (string, error) {
	out, err := d.client.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(d.table), Key: key(lookupPK(provider, subject), skLookup)})
	if err != nil {
		return "", err
	}
	if out.Item == nil {
		return "", ErrNotFound
	}
	return readString(out.Item["player_id"]), nil
}

// maxLinkTokens bounds the refresh tokens CreateLink updates in its
// transaction, which DynamoDB limits to 100 items. A guest has one.
const maxLinkTokens = 90

// CreateLink implements Store. It writes the link, its lookup and the tokens'
// expiry in one transaction, which also checks the player still exists.
func (d *DynamoDB) CreateLink(ctx context.Context, l Link, tokenExpiresAt time.Time) error {
	out, err := d.client.Query(ctx, &dynamodb.QueryInput{
		TableName:              aws.String(d.table),
		KeyConditionExpression: aws.String("pk = :pk AND begins_with(sk, :refresh)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk":      str(playerPK(l.PlayerID)),
			":refresh": str(refreshPrefix),
		},
		ProjectionExpression: aws.String("pk, sk"),
		Limit:                aws.Int32(maxLinkTokens + 1),
	})
	if err != nil {
		return err
	}
	if len(out.Items) > maxLinkTokens {
		return fmt.Errorf("store: player has over %d refresh tokens", maxLinkTokens)
	}
	linkedAt := str(l.LinkedAt.UTC().Format(timeLayout))
	lookup := key(lookupPK(l.Provider, l.Subject), skLookup)
	lookup["player_id"] = str(l.PlayerID)
	lookup["linked_at"] = linkedAt
	link := key(playerPK(l.PlayerID), linkPrefix+l.Provider)
	link["subject"] = str(l.Subject)
	link["linked_at"] = linkedAt
	steps := []types.TransactWriteItem{
		d.profileExists(l.PlayerID),
		{Put: &types.Put{TableName: aws.String(d.table), Item: lookup, ConditionExpression: aws.String("attribute_not_exists(pk)")}},
		{Put: &types.Put{TableName: aws.String(d.table), Item: link, ConditionExpression: aws.String("attribute_not_exists(pk)")}},
	}
	expires := str(tokenExpiresAt.UTC().Format(timeLayout))
	for _, item := range out.Items {
		steps = append(steps, types.TransactWriteItem{Update: &types.Update{
			TableName:                 aws.String(d.table),
			Key:                       map[string]types.AttributeValue{"pk": item["pk"], "sk": item["sk"]},
			UpdateExpression:          aws.String("SET expires_at = :e"),
			ConditionExpression:       aws.String("attribute_exists(pk)"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":e": expires},
		}})
	}
	_, err = d.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: steps})
	switch failedStep(err) {
	case -1:
		return err
	case 0:
		return ErrNotFound
	default:
		// The account or player was linked at the same moment, or a token was
		// deleted: the caller reads again and decides.
		return ErrExists
	}
}

// DeleteStaleLink implements Store.
func (d *DynamoDB) DeleteStaleLink(ctx context.Context, provider, subject, playerID string) error {
	_, err := d.client.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName:                 aws.String(d.table),
		Key:                       key(lookupPK(provider, subject), skLookup),
		ConditionExpression:       aws.String("player_id = :p"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":p": str(playerID)},
	})
	var failed *types.ConditionalCheckFailedException
	if errors.As(err, &failed) {
		return nil
	}
	return err
}

// failedStep returns the index of the first transaction step whose condition
// failed, or -1 if err is not a failed condition (including nil).
func failedStep(err error) int {
	var canceled *types.TransactionCanceledException
	if !errors.As(err, &canceled) {
		return -1
	}
	for i, reason := range canceled.CancellationReasons {
		if aws.ToString(reason.Code) == "ConditionalCheckFailed" {
			return i
		}
	}
	return -1
}

func conditionToNotFound(err error) error {
	var failed *types.ConditionalCheckFailedException
	if errors.As(err, &failed) {
		return ErrNotFound
	}
	return err
}

func readString(v types.AttributeValue) string {
	if s, ok := v.(*types.AttributeValueMemberS); ok {
		return s.Value
	}
	return ""
}

func parseTime(v types.AttributeValue) (time.Time, error) {
	return time.Parse(timeLayout, readString(v))
}
