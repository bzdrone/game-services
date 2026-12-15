// Command api is the Lambda entry point. It loads keys and the proof-of-work
// difficulty from SSM Parameter Store at cold start, re-reads the difficulty
// at most once a minute, and adapts API Gateway HTTP API (payload 2.0) events
// to the net/http handler.
//
// Environment:
//
//	TABLE_NAME            DynamoDB table
//	ISSUER                token issuer URL (where the .well-known files are served)
//	SIGNING_KEY_ID        key ID published in the JWKS
//	SIGNING_KEY_PARAM     SSM SecureString holding the RSA private key (PKCS#8 PEM)
//	MAC_KEY_PARAM         SSM SecureString holding the HMAC key (base64, 32+ bytes)
//	POW_DIFFICULTY_PARAM  SSM String holding the proof-of-work difficulty in leading zero bits (0–32)
//	LEADERBOARD_TABLE_NAME  DynamoDB table for leaderboards
//	BOARD_BUCKET          S3 bucket for published board files
//	BOARD_PREFIX          key prefix in that bucket; nothing is written outside it
//	BOARD_URL             public HTTPS URL serving that prefix
//	SERVERS_TABLE_NAME    optional; DynamoDB table for server browser. Unset turns servers off
//	GOOGLE_CLIENT_ID      optional; Google OAuth client ID (public). Unset turns linking off
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/ssm"

	"gameservices/internal/app"
	"gameservices/internal/boardfiles"
	"gameservices/internal/keys"
	"gameservices/internal/pow"
	"gameservices/internal/store"
)

func main() {
	handler, err := setup(context.Background())
	if err != nil {
		log.Fatalf("startup: %v", err)
	}
	lambda.Start(func(ctx context.Context, ev events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
		return serve(ctx, handler, ev)
	})
}

func setup(ctx context.Context) (http.Handler, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	env := func(name string) (string, error) {
		v := os.Getenv(name)
		if v == "" {
			return "", fmt.Errorf("%s is not set", name)
		}
		return v, nil
	}
	table, err := env("TABLE_NAME")
	if err != nil {
		return nil, err
	}
	issuer, err := env("ISSUER")
	if err != nil {
		return nil, err
	}
	keyID, err := env("SIGNING_KEY_ID")
	if err != nil {
		return nil, err
	}
	keyParam, err := env("SIGNING_KEY_PARAM")
	if err != nil {
		return nil, err
	}
	macParam, err := env("MAC_KEY_PARAM")
	if err != nil {
		return nil, err
	}
	diffParam, err := env("POW_DIFFICULTY_PARAM")
	if err != nil {
		return nil, err
	}
	boardTable, err := env("LEADERBOARD_TABLE_NAME")
	if err != nil {
		return nil, err
	}
	boardBucket, err := env("BOARD_BUCKET")
	if err != nil {
		return nil, err
	}
	boardPrefix, err := env("BOARD_PREFIX")
	if err != nil {
		return nil, err
	}
	boardURL, err := env("BOARD_URL")
	if err != nil {
		return nil, err
	}

	params := ssm.NewFromConfig(cfg)
	difficulty, err := pow.NewReloadingDifficulty(ctx, func(ctx context.Context) (string, error) {
		return loadParam(ctx, params, diffParam)
	}, nil)
	if err != nil {
		return nil, err
	}
	keyPEM, err := loadParam(ctx, params, keyParam)
	if err != nil {
		return nil, err
	}
	signingKey, err := keys.ParseSigningKey(keyPEM)
	if err != nil {
		return nil, err
	}
	macB64, err := loadParam(ctx, params, macParam)
	if err != nil {
		return nil, err
	}
	macKey, err := keys.ParseMACKey(macB64)
	if err != nil {
		return nil, err
	}

	db := dynamodb.NewFromConfig(cfg)
	var serverStore store.Servers
	if serversTable := os.Getenv("SERVERS_TABLE_NAME"); serversTable != "" {
		serverStore = store.NewDynamoServers(db, serversTable)
	}
	built, err := app.Build(app.Settings{
		Issuer:        issuer,
		SigningKey:    signingKey,
		SigningKeyID:  keyID,
		MACKey:        macKey,
		PowDifficulty: difficulty,
		Store:         store.NewDynamoDB(db, table),
		Leaderboard:   store.NewDynamoLeaderboard(db, boardTable),
		BoardFiles:    boardfiles.NewS3(s3.NewFromConfig(cfg), boardBucket, boardPrefix),
		BoardURL:      strings.TrimSuffix(boardURL, "/"),
		// Optional: without it the server browser routes answer 503 servers_unavailable.
		Servers: serverStore,
		// Optional: without it the linking routes answer 503 linking_unavailable.
		GoogleClientID: os.Getenv("GOOGLE_CLIENT_ID"),
	})
	if err != nil {
		return nil, err
	}
	return built.Handler, nil
}

func loadParam(ctx context.Context, client *ssm.Client, name string) (string, error) {
	out, err := client.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name), WithDecryption: aws.Bool(true)})
	if err != nil {
		return "", fmt.Errorf("SSM parameter %s: %w", name, err)
	}
	return aws.ToString(out.Parameter.Value), nil
}

// serve adapts one API Gateway event to the handler.
func serve(ctx context.Context, h http.Handler, ev events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	body := []byte(ev.Body)
	if ev.IsBase64Encoded {
		decoded, err := base64.StdEncoding.DecodeString(ev.Body)
		if err != nil {
			return events.APIGatewayV2HTTPResponse{StatusCode: http.StatusBadRequest}, nil
		}
		body = decoded
	}
	u := &url.URL{Path: ev.RawPath, RawQuery: ev.RawQueryString}
	req, err := http.NewRequestWithContext(ctx, ev.RequestContext.HTTP.Method, u.String(), bytes.NewReader(body))
	if err != nil {
		return events.APIGatewayV2HTTPResponse{StatusCode: http.StatusBadRequest}, nil
	}
	for k, v := range ev.Headers {
		req.Header.Set(k, v)
	}
	req.ContentLength = int64(len(body))
	req.RemoteAddr = ev.RequestContext.HTTP.SourceIP

	w := &responseWriter{header: http.Header{}, status: http.StatusOK}
	h.ServeHTTP(w, req)

	headers := map[string]string{}
	for k, v := range w.header {
		headers[k] = strings.Join(v, ",")
	}
	return events.APIGatewayV2HTTPResponse{StatusCode: w.status, Headers: headers, Body: w.body.String()}, nil
}

type responseWriter struct {
	header      http.Header
	body        bytes.Buffer
	status      int
	wroteHeader bool
}

func (w *responseWriter) Header() http.Header { return w.header }

func (w *responseWriter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.status = status
		w.wroteHeader = true
	}
}

func (w *responseWriter) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(b)
}
