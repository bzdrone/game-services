package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// DynamoServers stores server listings in their own table with partition key
// "pk" and sort key "sk":
//
//	listing      (SERVICE#<service>, EP#<public_ip>#<lan_address>#<port>)
//	ID lookup    (SERVER#<server_id>, META)
//	membership   (PLAYER#<owner_id>, SERVER#<server_id>)
type DynamoServers struct {
	client *dynamodb.Client
	table  string
}

// NewDynamoServers returns a DynamoDB server store for table.
func NewDynamoServers(client *dynamodb.Client, table string) *DynamoServers {
	return &DynamoServers{client: client, table: table}
}

const (
	servicePrefix = "SERVICE#"
	serverPrefix  = "SERVER#"
	epPrefix      = "EP#"
	skMeta        = "META"
)

func servicePK(service string) string { return servicePrefix + service }
func serverPK(id string) string       { return serverPrefix + id }

// LoadServerByEndpoint implements Servers.
func (d *DynamoServers) LoadServerByEndpoint(ctx context.Context, service, endpointKey string) (Server, error) {
	out, err := d.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(d.table),
		Key:            key(servicePK(service), endpointKey),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return Server{}, err
	}
	if out.Item == nil {
		return Server{}, ErrNotFound
	}
	return parseServerItem(out.Item)
}

// LoadServerByID implements Servers.
func (d *DynamoServers) LoadServerByID(ctx context.Context, serverID string) (Server, error) {
	meta, err := d.client.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(d.table),
		Key:            key(serverPK(serverID), skMeta),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return Server{}, err
	}
	if meta.Item == nil {
		return Server{}, ErrNotFound
	}
	service := readString(meta.Item["service"])
	ep := readString(meta.Item["endpoint_key"])
	if service == "" || ep == "" {
		return Server{}, ErrNotFound
	}
	s, err := d.LoadServerByEndpoint(ctx, service, ep)
	if err != nil {
		return Server{}, err
	}
	if s.ID != serverID {
		return Server{}, ErrNotFound
	}
	return s, nil
}

// SaveServer implements Servers.
func (d *DynamoServers) SaveServer(ctx context.Context, s Server, previousID string, now time.Time) error {
	ep := EndpointKey(s.PublicIP, s.LANAddress, s.Port)
	ttlVal := num(s.ExpiresAt.Unix())
	expiresStr := str(s.ExpiresAt.UTC().Format(timeLayout))

	listing := key(servicePK(s.Service), ep)
	listing["server_id"] = str(s.ID)
	listing["owner_id"] = str(s.OwnerID)
	listing["service"] = str(s.Service)
	listing["public_ip"] = str(s.PublicIP)
	listing["port"] = num(int64(s.Port))
	listing["players"] = num(int64(s.Players))
	listing["max_players"] = num(int64(s.MaxPlayers))
	listing["registered_at"] = str(s.RegisteredAt.UTC().Format(timeLayout))
	listing["expires_at"] = expiresStr
	listing["ttl"] = ttlVal
	if s.LANAddress != "" {
		listing["lan_address"] = str(s.LANAddress)
	}
	if s.WANPort > 0 {
		listing["wan_port"] = num(int64(s.WANPort))
	}
	if s.DisplayName != "" {
		listing["display_name"] = str(s.DisplayName)
	}
	if s.Region != "" {
		listing["region"] = str(s.Region)
	}

	listingPut := &types.Put{TableName: aws.String(d.table), Item: listing}
	if previousID != "" {
		listingPut.ConditionExpression = aws.String("server_id = :prev AND owner_id = :owner")
		listingPut.ExpressionAttributeValues = map[string]types.AttributeValue{
			":prev":  str(previousID),
			":owner": str(s.OwnerID),
		}
	} else {
		listingPut.ConditionExpression = aws.String("attribute_not_exists(pk) OR #ttl <= :now")
		listingPut.ExpressionAttributeNames = map[string]string{"#ttl": "ttl"}
		listingPut.ExpressionAttributeValues = map[string]types.AttributeValue{":now": num(now.Unix())}
	}

	meta := key(serverPK(s.ID), skMeta)
	meta["owner_id"] = str(s.OwnerID)
	meta["service"] = str(s.Service)
	meta["endpoint_key"] = str(ep)
	meta["expires_at"] = expiresStr
	meta["ttl"] = ttlVal

	member := key(playerPK(s.OwnerID), serverPK(s.ID))
	member["service"] = str(s.Service)
	member["endpoint_key"] = str(ep)
	member["expires_at"] = expiresStr
	member["ttl"] = ttlVal

	_, err := d.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			{Put: listingPut},
			{Put: &types.Put{TableName: aws.String(d.table), Item: meta}},
			{Put: &types.Put{TableName: aws.String(d.table), Item: member}},
		},
	})
	return transactionToConflict(err)
}

// UpdateServerWANPort implements Servers.
func (d *DynamoServers) UpdateServerWANPort(ctx context.Context, s Server, now time.Time) error {
	ep := EndpointKey(s.PublicIP, s.LANAddress, s.Port)
	values := map[string]types.AttributeValue{
		":id":    str(s.ID),
		":owner": str(s.OwnerID),
		":now":   num(now.Unix()),
	}
	update := "REMOVE wan_port"
	if s.WANPort > 0 {
		update = "SET wan_port = :wp"
		values[":wp"] = num(int64(s.WANPort))
	}
	_, err := d.client.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(d.table),
		Key:                       key(servicePK(s.Service), ep),
		UpdateExpression:          aws.String(update),
		ConditionExpression:       aws.String("server_id = :id AND owner_id = :owner AND #ttl > :now"),
		ExpressionAttributeNames:  map[string]string{"#ttl": "ttl"},
		ExpressionAttributeValues: values,
	})
	var failed *types.ConditionalCheckFailedException
	if errors.As(err, &failed) {
		return ErrConflict
	}
	return err
}

// ListServiceServers implements Servers.
func (d *DynamoServers) ListServiceServers(ctx context.Context, service string, limit int) ([]Server, error) {
	var out []Server
	var startKey map[string]types.AttributeValue
	for {
		in := &dynamodb.QueryInput{
			TableName:              aws.String(d.table),
			KeyConditionExpression: aws.String("pk = :pk AND begins_with(sk, :ep)"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":pk": str(servicePK(service)),
				":ep": str(epPrefix),
			},
			ExclusiveStartKey: startKey,
		}
		if limit > 0 {
			remaining := limit - len(out)
			if remaining <= 0 {
				break
			}
			in.Limit = aws.Int32(int32(remaining))
		}
		page, err := d.client.Query(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			s, err := parseServerItem(item)
			if err != nil {
				return nil, err
			}
			out = append(out, s)
			if limit > 0 && len(out) >= limit {
				return out, nil
			}
		}
		if len(page.LastEvaluatedKey) == 0 {
			break
		}
		startKey = page.LastEvaluatedKey
	}
	return out, nil
}

// ListPlayerServers implements Servers.
func (d *DynamoServers) ListPlayerServers(ctx context.Context, playerID string) ([]ServerRef, error) {
	var refs []ServerRef
	p := dynamodb.NewQueryPaginator(d.client, &dynamodb.QueryInput{
		TableName:              aws.String(d.table),
		KeyConditionExpression: aws.String("pk = :pk AND begins_with(sk, :srv)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk":  str(playerPK(playerID)),
			":srv": str(serverPrefix),
		},
	})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			exp, err := parseTime(item["expires_at"])
			if err != nil {
				return nil, err
			}
			refs = append(refs, ServerRef{
				ID:          strings.TrimPrefix(readString(item["sk"]), serverPrefix),
				OwnerID:     playerID,
				Service:     readString(item["service"]),
				EndpointKey: readString(item["endpoint_key"]),
				ExpiresAt:   exp,
			})
		}
	}
	return refs, nil
}

// DeleteServer implements Servers.
func (d *DynamoServers) DeleteServer(ctx context.Context, ref ServerRef) error {
	_, err := d.client.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName:                 aws.String(d.table),
		Key:                       key(servicePK(ref.Service), ref.EndpointKey),
		ConditionExpression:       aws.String("server_id = :id"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":id": str(ref.ID)},
	})
	var failed *types.ConditionalCheckFailedException
	if err != nil && !errors.As(err, &failed) {
		return err
	}
	_, err = d.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			{Delete: &types.Delete{TableName: aws.String(d.table), Key: key(serverPK(ref.ID), skMeta)}},
			{Delete: &types.Delete{TableName: aws.String(d.table), Key: key(playerPK(ref.OwnerID), serverPK(ref.ID))}},
		},
	})
	return err
}

func parseServerItem(item map[string]types.AttributeValue) (Server, error) {
	port, err := readNumber(item["port"])
	if err != nil {
		return Server{}, err
	}
	players, err := readNumber(item["players"])
	if err != nil {
		return Server{}, err
	}
	maxPlayers, err := readNumber(item["max_players"])
	if err != nil {
		return Server{}, err
	}
	var wanPort int64
	if v, ok := item["wan_port"]; ok {
		wanPort, err = readNumber(v)
		if err != nil {
			return Server{}, err
		}
	}
	registered, err := parseTime(item["registered_at"])
	if err != nil {
		return Server{}, err
	}
	expires, err := parseTime(item["expires_at"])
	if err != nil {
		return Server{}, err
	}
	return Server{
		ID:           readString(item["server_id"]),
		OwnerID:      readString(item["owner_id"]),
		Service:      readString(item["service"]),
		PublicIP:     readString(item["public_ip"]),
		LANAddress:   readString(item["lan_address"]),
		Port:         int(port),
		WANPort:      int(wanPort),
		DisplayName:  readString(item["display_name"]),
		Players:      int(players),
		MaxPlayers:   int(maxPlayers),
		Region:       readString(item["region"]),
		RegisteredAt: registered,
		ExpiresAt:    expires,
	}, nil
}
