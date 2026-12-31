package notification

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/moepig/fmlocal/internal/app/ports"
	mm "github.com/moepig/fmlocal/internal/domain/matchmaking"
)

// HTTPDoer mirrors *http.Client for dependency injection in tests.
//
//go:generate mockgen -destination=mocks/mock_httpdoer.go -package=mocks . HTTPDoer
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

type SNSHTTPPublisher struct {
	URL        string
	Translator *Translator
	IDs        ports.IDGenerator
	Doer       HTTPDoer
}

func NewSNSHTTPPublisher(url string, translator *Translator, ids ports.IDGenerator, doer HTTPDoer) *SNSHTTPPublisher {
	if doer == nil {
		doer = http.DefaultClient
	}
	return &SNSHTTPPublisher{URL: url, Translator: translator, IDs: ids, Doer: doer}
}

func (p *SNSHTTPPublisher) Publish(ctx context.Context, e mm.Event) error {
	envelope, err := p.Translator.MarshalContext(ctx, e)
	if err != nil {
		return err
	}
	note := newSNSNotification(envelope, p.IDs.NewID(), e.OccurredAt())
	body, err := json.Marshal(note)
	if err != nil {
		return fmt.Errorf("notification: marshal sns notification: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("notification: build sns request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-amz-sns-message-type", "Notification")
	req.Header.Set("x-amz-sns-message-id", note.MessageID)
	req.Header.Set("x-amz-sns-topic-arn", note.TopicARN)
	resp, err := p.Doer.Do(req)
	if err != nil {
		return fmt.Errorf("notification: sns http post: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("notification: sns http subscriber returned %d", resp.StatusCode)
	}
	return nil
}

var _ ports.EventPublisher = (*SNSHTTPPublisher)(nil)
