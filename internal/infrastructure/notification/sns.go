package notification

import "time"

// JSON envelope for an SNS Notification with Raw Message Delivery disabled.
type SNSNotification struct {
	Type             string `json:"Type"`
	MessageID        string `json:"MessageId"`
	TopicARN         string `json:"TopicArn"`
	Subject          string `json:"Subject,omitempty"`
	Message          string `json:"Message"`
	Timestamp        string `json:"Timestamp"`
	SignatureVersion string `json:"SignatureVersion"`
	Signature        string `json:"Signature"`
	SigningCertURL   string `json:"SigningCertURL"`
	UnsubscribeURL   string `json:"UnsubscribeURL"`
}

const placeholderTopicARN = "arn:aws:sns:local:000000000000:fmlocal"

func newSNSNotification(message []byte, messageID string, occurredAt time.Time) SNSNotification {
	return SNSNotification{
		Type:             "Notification",
		MessageID:        messageID,
		TopicARN:         placeholderTopicARN,
		Message:          string(message),
		Timestamp:        occurredAt.UTC().Format(time.RFC3339Nano),
		SignatureVersion: "1",
		Signature:        "fmlocal-unsigned",
		SigningCertURL:   "http://fmlocal.local/cert.pem",
		UnsubscribeURL:   "http://fmlocal.local/unsubscribe",
	}
}
