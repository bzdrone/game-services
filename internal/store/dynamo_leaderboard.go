package store

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// DynamoLeaderboard stores leaderboards in their own table, with partition
// key "pk" and sort key "sk":
//
//	best entry   (BOARD#<board>, PLAYER#<id>)  score, display name, times
//	top list     (BOARD#<board>, TOP)          version, entries as JSON
//	membership   (PLAYER#<id>, BOARD#<board>)  no attributes
type DynamoLeaderboard struct {
	client *dynamodb.Client
	table  string
}

// NewDynamoLeaderboard returns a DynamoDB leaderboard store for table.
func NewDynamoLeaderboard(client *dynamodb.Client, table string) *DynamoLeaderboard {
	return &DynamoLeaderboard{client: client, table: table}
}

const (
	boardPrefix = "BOARD#"
	skTop       = "TOP"
)

func boardPK(board string) string { return boardPrefix + board }

func num(n int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(n, 10)}
}

func readNumber(v types.AttributeValue) (int64, error) {
	n, ok := v.(*types.AttributeValueMemberN)
	if !ok {
		return 0, errors.New("store: number attribute missing")
	}
	return strconv.ParseInt(n.Value, 10, 64)
}

// formatOptionalTime keeps the time's own UTC offset: a finish time is the
// device's, and its date is shown as the player saw it.
func formatOptionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(timeLayout)
}

func parseOptionalTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(timeLayout, s)
}

// LoadBest implements Leaderboard.
func (d *DynamoLeaderboard) LoadBest(ctx context.Context, board, playerID string) (BoardEntry, error) {
	out, err := d.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(d.table), Key: key(boardPK(board), playerPK(playerID)), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return BoardEntry{}, err
	}
	if out.Item == nil {
		return BoardEntry{}, ErrNotFound
	}
	score, err := readNumber(out.Item["score"])
	if err != nil {
		return BoardEntry{}, err
	}
	finished, err := parseOptionalTime(readString(out.Item["finished_at"]))
	if err != nil {
		return BoardEntry{}, err
	}
	received, err := parseTime(out.Item["received_at"])
	if err != nil {
		return BoardEntry{}, err
	}
	return BoardEntry{
		PlayerID: playerID, DisplayName: readString(out.Item["display_name"]),
		Score: score, FinishedAt: finished, ReceivedAt: received,
	}, nil
}

// SaveBest implements Leaderboard with one transaction: the entry,
// conditional on the stored score, and the membership.
func (d *DynamoLeaderboard) SaveBest(ctx context.Context, board string, e BoardEntry, previous *BoardEntry) error {
	entry := key(boardPK(board), playerPK(e.PlayerID))
	entry["score"] = num(e.Score)
	entry["display_name"] = str(e.DisplayName)
	entry["received_at"] = str(e.ReceivedAt.UTC().Format(timeLayout))
	if f := formatOptionalTime(e.FinishedAt); f != "" {
		entry["finished_at"] = str(f)
	}
	put := &types.Put{TableName: aws.String(d.table), Item: entry, ConditionExpression: aws.String("attribute_not_exists(pk)")}
	if previous != nil {
		put.ConditionExpression = aws.String("score = :old")
		put.ExpressionAttributeValues = map[string]types.AttributeValue{":old": num(previous.Score)}
	}
	_, err := d.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			{Put: put},
			{Put: &types.Put{TableName: aws.String(d.table), Item: key(playerPK(e.PlayerID), boardPK(board))}},
		},
	})
	return transactionToConflict(err)
}

// topEntry is how a top-list entry is kept in the item's JSON attribute.
type topEntry struct {
	PlayerID    string `json:"p"`
	DisplayName string `json:"n"`
	Score       int64  `json:"s"`
	FinishedAt  string `json:"f,omitempty"`
	ReceivedAt  string `json:"r"`
}

// LoadTop implements Leaderboard.
func (d *DynamoLeaderboard) LoadTop(ctx context.Context, board string) (TopList, error) {
	out, err := d.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(d.table), Key: key(boardPK(board), skTop), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return TopList{}, err
	}
	if out.Item == nil {
		return TopList{}, nil
	}
	version, err := readNumber(out.Item["version"])
	if err != nil {
		return TopList{}, err
	}
	var stored []topEntry
	if err := json.Unmarshal([]byte(readString(out.Item["entries"])), &stored); err != nil {
		return TopList{}, err
	}
	list := TopList{Version: version, Entries: make([]BoardEntry, 0, len(stored))}
	for _, s := range stored {
		finished, err := parseOptionalTime(s.FinishedAt)
		if err != nil {
			return TopList{}, err
		}
		received, err := time.Parse(timeLayout, s.ReceivedAt)
		if err != nil {
			return TopList{}, err
		}
		list.Entries = append(list.Entries, BoardEntry{
			PlayerID: s.PlayerID, DisplayName: s.DisplayName, Score: s.Score, FinishedAt: finished, ReceivedAt: received,
		})
	}
	return list, nil
}

// SaveTop implements Leaderboard.
func (d *DynamoLeaderboard) SaveTop(ctx context.Context, board string, entries []BoardEntry, previous int64) error {
	stored := make([]topEntry, 0, len(entries))
	for _, e := range entries {
		stored = append(stored, topEntry{
			PlayerID: e.PlayerID, DisplayName: e.DisplayName, Score: e.Score,
			FinishedAt: formatOptionalTime(e.FinishedAt), ReceivedAt: e.ReceivedAt.UTC().Format(timeLayout),
		})
	}
	data, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	item := key(boardPK(board), skTop)
	item["version"] = num(previous + 1)
	item["entries"] = str(string(data))
	in := &dynamodb.PutItemInput{TableName: aws.String(d.table), Item: item, ConditionExpression: aws.String("attribute_not_exists(pk)")}
	if previous != 0 {
		in.ConditionExpression = aws.String("version = :v")
		in.ExpressionAttributeValues = map[string]types.AttributeValue{":v": num(previous)}
	}
	_, err = d.client.PutItem(ctx, in)
	var failed *types.ConditionalCheckFailedException
	if errors.As(err, &failed) {
		return ErrConflict
	}
	return err
}

// ListPlayerBoards implements Leaderboard with one query of the player's
// membership partition.
func (d *DynamoLeaderboard) ListPlayerBoards(ctx context.Context, playerID string) ([]string, error) {
	var boards []string
	p := dynamodb.NewQueryPaginator(d.client, &dynamodb.QueryInput{
		TableName:              aws.String(d.table),
		KeyConditionExpression: aws.String("pk = :pk AND begins_with(sk, :b)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": str(playerPK(playerID)), ":b": str(boardPrefix),
		},
		ProjectionExpression: aws.String("sk"),
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			boards = append(boards, strings.TrimPrefix(readString(item["sk"]), boardPrefix))
		}
	}
	return boards, nil
}

// DeleteBest implements Leaderboard, removing the entry and the membership
// together.
func (d *DynamoLeaderboard) DeleteBest(ctx context.Context, board, playerID string) error {
	_, err := d.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			{Delete: &types.Delete{TableName: aws.String(d.table), Key: key(boardPK(board), playerPK(playerID))}},
			{Delete: &types.Delete{TableName: aws.String(d.table), Key: key(playerPK(playerID), boardPK(board))}},
		},
	})
	return err
}

func transactionToConflict(err error) error {
	var canceled *types.TransactionCanceledException
	if errors.As(err, &canceled) {
		for _, reason := range canceled.CancellationReasons {
			if aws.ToString(reason.Code) == "ConditionalCheckFailed" {
				return ErrConflict
			}
		}
	}
	return err
}
