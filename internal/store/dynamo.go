package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// DynamoDB stores players in one table with partition key "pk" and sort key
// "sk": the profile at (PLAYER#<id>, PROFILE) and each refresh token at
// (PLAYER#<id>, REFRESH#<token id>).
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
	timeLayout    = time.RFC3339
)

func playerPK(id string) string { return "PLAYER#" + id }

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

	token := key(playerPK(p.ID), refreshPrefix+r.TokenID)
	token["secret_hash"] = str(r.SecretHash)
	token["created_at"] = str(r.CreatedAt.UTC().Format(timeLayout))
	token["last_used_at"] = str(r.LastUsedAt.UTC().Format(timeLayout))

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
	return RefreshRecord{
		PlayerID:   playerID,
		TokenID:    tokenID,
		SecretHash: readString(out.Item["secret_hash"]),
		CreatedAt:  created,
		LastUsedAt: used,
	}, nil
}

// MarkRefreshTokenUsed implements Store.
func (d *DynamoDB) MarkRefreshTokenUsed(ctx context.Context, playerID, tokenID string, at time.Time) error {
	_, err := d.client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(d.table),
		Key:                       key(playerPK(playerID), refreshPrefix+tokenID),
		UpdateExpression:          aws.String("SET last_used_at = :t"),
		ConditionExpression:       aws.String("attribute_exists(pk)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":t": str(at.UTC().Format(timeLayout))},
	})
	return conditionToNotFound(err)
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

// DeletePlayer implements Store. It deletes every item in the player's
// partition, retrying items DynamoDB reports as unprocessed.
func (d *DynamoDB) DeletePlayer(ctx context.Context, playerID string) error {
	var keys []map[string]types.AttributeValue
	p := dynamodb.NewQueryPaginator(d.client, &dynamodb.QueryInput{
		TableName:                 aws.String(d.table),
		KeyConditionExpression:    aws.String("pk = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": str(playerPK(playerID))},
		ProjectionExpression:      aws.String("pk, sk"),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, item := range page.Items {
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
