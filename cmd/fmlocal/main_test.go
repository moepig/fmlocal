package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moepig/fmlocal/internal/app/defaults/idgen"
	mm "github.com/moepig/fmlocal/internal/domain/matchmaking"
	"github.com/moepig/fmlocal/internal/infrastructure/notification"
	"github.com/moepig/fmlocal/internal/system/configfile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunPortConflictStopsOtherProcesses(t *testing.T) {
	for _, failed := range []string{"aws api", "webui"} {
		t.Run(failed, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = listener.Close() }()
			port, err := strconv.Atoi(strings.TrimPrefix(listener.Addr().String(), "127.0.0.1:"))
			if err != nil {
				t.Fatal(err)
			}
			cfg := &configfile.Loaded{TickInterval: time.Hour}
			if failed == "aws api" {
				cfg.AWSAPIPort = port
			} else {
				cfg.WebUIPort = port
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil))) }()
			select {
			case err := <-result:
				if err == nil || !strings.Contains(err.Error(), failed) {
					t.Fatalf("run error = %v", err)
				}
			case <-ctx.Done():
				t.Fatal("run did not stop after port conflict")
			}
		})
	}
}

func TestBuildPublishers_SQSMessageBodies(t *testing.T) {
	for _, kind := range []string{"sqs_sns", "sqs_sns_raw_delivery"} {
		t.Run(kind, func(t *testing.T) {
			const queueURL = "http://sqs.example/000000000000/events"
			messages := make(chan string, 1)
			sqsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input struct {
					QueueURL    string `json:"QueueUrl"`
					MessageBody string
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				assert.Equal(t, "AmazonSQS.SendMessage", r.Header.Get("X-Amz-Target"))
				assert.Equal(t, queueURL, input.QueueURL)
				messages <- input.MessageBody
				w.Header().Set("Content-Type", "application/x-amz-json-1.0")
				_, _ = io.WriteString(w, `{"MessageId":"sqs-message-id"}`)
			}))
			defer sqsServer.Close()

			path := filepath.Join(t.TempDir(), "config.yaml")
			err := os.WriteFile(path, []byte(fmt.Sprintf(`
server:
  awsApiPort: 9080
  webUIPort: 9081
publishers:
  - id: sink
    kind: %s
    enabled: true
    queueUrl: %s
    awsEndpoint: %s
`, kind, queueURL, sqsServer.URL)), 0o600)
			require.NoError(t, err)
			cfg, err := configfile.LoadFile(path)
			require.NoError(t, err)
			publishers, err := buildPublishers(t.Context(), cfg, idgen.NewSequence("id-"))
			require.NoError(t, err)
			require.Contains(t, publishers, "sink")

			now := time.Date(2026, 4, 18, 10, 0, 0, 0, time.UTC)
			event := mm.NewMatchmakingSucceeded("cfg", "m1", []mm.TicketID{"t1"}, now)
			require.NoError(t, publishers["sink"].Publish(t.Context(), event))
			require.Len(t, messages, 1)
			body := <-messages

			var snsMessageID string
			if kind == "sqs_sns" {
				var note notification.SNSNotification
				require.NoError(t, json.Unmarshal([]byte(body), &note))
				assert.Equal(t, "Notification", note.Type)
				assert.NotEmpty(t, note.MessageID)
				assert.Equal(t, "arn:aws:sns:local:000000000000:fmlocal", note.TopicARN)
				assert.Equal(t, now.Format(time.RFC3339Nano), note.Timestamp)
				assert.Equal(t, "fmlocal-unsigned", note.Signature)
				snsMessageID = note.MessageID
				body = note.Message
			}
			var eventBody notification.EventBridgeEnvelope
			require.NoError(t, json.Unmarshal([]byte(body), &eventBody))
			assert.NotEmpty(t, eventBody.ID)
			assert.NotEqual(t, snsMessageID, eventBody.ID)
			assert.Equal(t, "aws.gamelift", eventBody.Source)
			assert.Equal(t, "MatchmakingSucceeded", eventBody.Detail.Type)
			assert.Equal(t, "m1", eventBody.Detail.MatchID)
		})
	}
}
