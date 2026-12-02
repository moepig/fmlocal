package notification

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/moepig/fmlocal/internal/app/ports"
	mm "github.com/moepig/fmlocal/internal/domain/matchmaking"
)

// SQSClient is the minimum *sqs.Client surface needed by the publisher.
//
//go:generate mockgen -destination=mocks/mock_sqs.go -package=mocks . SQSClient
type SQSClient interface {
	SendMessage(ctx context.Context, in *sqs.SendMessageInput, opts ...func(*sqs.Options)) (*sqs.SendMessageOutput, error)
}

type SQSPublisher struct {
	QueueURL      string
	Translator    *Translator
	Client        SQSClient
	snsMessageIDs ports.IDGenerator
}

func NewSQSPublisher(queueURL string, translator *Translator, client SQSClient) *SQSPublisher {
	return &SQSPublisher{QueueURL: queueURL, Translator: translator, Client: client}
}

func NewSQSSNSPublisher(queueURL string, translator *Translator, ids ports.IDGenerator, client SQSClient) *SQSPublisher {
	publisher := NewSQSPublisher(queueURL, translator, client)
	publisher.snsMessageIDs = ids
	return publisher
}

func (p *SQSPublisher) Publish(ctx context.Context, e mm.Event) error {
	body, err := p.Translator.MarshalContext(ctx, e)
	if err != nil {
		return err
	}
	if p.snsMessageIDs != nil {
		note := newSNSNotification(body, p.snsMessageIDs.NewID(), e.OccurredAt())
		body, err = json.Marshal(note)
		if err != nil {
			return fmt.Errorf("notification: marshal sns notification: %w", err)
		}
	}
	_, err = p.Client.SendMessage(ctx, &sqs.SendMessageInput{
		QueueUrl:    aws.String(p.QueueURL),
		MessageBody: aws.String(string(body)),
	})
	if err != nil {
		return fmt.Errorf("notification: sqs send: %w", err)
	}
	return nil
}

var _ ports.EventPublisher = (*SQSPublisher)(nil)
