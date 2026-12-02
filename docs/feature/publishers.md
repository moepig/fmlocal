# Event publishers

fmlocal emits a lifecycle event every time a matchmaking ticket changes state. Publishers are the outbound adapters that deliver those events to external listeners so a FlexMatch client can observe progress the same way it would against real AWS GameLift. This page is the single reference for which publishers exist, what they deliver, and how they behave.

## Role in the pipeline

When a ticket transitions, the `Ticket` aggregate records a `matchmaking.Event` into its internal buffer. After every mutation the application service (`Service.dispatchEvents`) drains that buffer and hands each event to the publisher bound to the ticket's configuration. The publisher owns the translation from the domain event into an AWS-flavored wire payload and the transport to the configured destination.

Publishers are wired per matchmaking configuration. Each `matchmakingConfigurations[*]` entry lists zero or more publisher IDs under `notificationTargets`; at startup the composition root builds the concrete publishers declared in the top-level `publishers:` section and binds them by ID. A configuration with multiple targets fans out (see below).

## Wire payload

Every publisher starts with the same AWS EventBridge envelope that GameLift publishes for FlexMatch. The publisher kind determines whether the envelope is put inside an SNS notification.

```json
{
  "version": "0",
  "id": "<uuid>",
  "detail-type": "GameLift Matchmaking Event",
  "source": "aws.gamelift",
  "account": "000000000000",
  "time": "2026-04-19T10:00:00Z",
  "region": "us-east-1",
  "resources": [
    "arn:aws:gamelift:us-east-1:000000000000:matchmakingconfiguration/<name>"
  ],
  "detail": {
    "type": "MatchmakingSucceeded",
    "tickets": [ { "ticketId": "...", "players": [ { "playerId": "...", "team": "..." } ] } ],
    "matchId": "...",
    "gameSessionInfo": { "players": [ { "playerId": "...", "team": "..." } ], "matchId": "..." }
  }
}
```

Every event carries a `gameSessionInfo` block whose `players` array is the match roster flattened across `tickets[]`. In STANDALONE mode no game session is created, so the connection fields (`ipAddress`, `port`, `gameSessionArn`, …) and `playerSessionId` are legitimately absent.

`detail.type` is the domain event name. fmlocal defines eight, matching the events real GameLift produces:

| Event name               | Emitted when                                                              |
|--------------------------|---------------------------------------------------------------------------|
| `MatchmakingSearching`   | `StartMatchmaking` creates a ticket, **or** a fully-accepted ticket returns to the pool after a proposed match fails acceptance (re-emitted, carrying `StatusReason`). |
| `PotentialMatchCreated`  | The engine proposes a match and tickets move to `PLACING` (or `REQUIRES_ACCEPTANCE` when acceptance is required); carries `acceptanceRequired` / `acceptanceTimeout`. |
| `AcceptMatch`            | A player records `ACCEPT` / `REJECT` via `AcceptMatch`.                    |
| `AcceptMatchCompleted`   | The acceptance phase settled — every player accepted (`Accepted`), a player rejected (`Rejected`), or the acceptance window elapsed (`TimedOut`). |
| `MatchmakingSucceeded`   | A proposal is finalized; every involved ticket moves to `COMPLETED`.      |
| `MatchmakingFailed`      | A queue-placement / internal failure. AWS reserves this for those cases and STANDALONE never hits them, so fmlocal does not emit it at runtime — it stays a valid `onlyEvents` name. Acceptance failures use `MatchmakingCancelled` instead (mirroring AWS, where the `CANCELLED` ticket status covers a proposed match players failed to accept). |
| `MatchmakingTimedOut`    | The request-level `requestTimeoutSeconds` elapsed before the ticket could match. An acceptance-timeout is **not** a `TIMED_OUT` outcome (see `MatchmakingCancelled`). |
| `MatchmakingCancelled`   | `StopMatchmaking` cancelled the ticket, **or** a proposal failed acceptance — the ticket that rejected or never responded is cancelled while every fully-accepted ticket returns to `SEARCHING`. Both carry reason `Cancelled`; `detail.message` is the ticket's `StatusMessage`, which names the cause. |

The detail fields populated per event type are implemented in `internal/infrastructure/notification/envelope.go`.

## Supported publishers

### `sns_http`

Posts the EventBridge envelope to an HTTP endpoint, wrapped in an SNS `Notification` message — mimicking an SNS topic with an HTTP subscription.

- **Use case.** Local development where a test listener exposes an HTTP endpoint and wants SNS-shaped POSTs. Convenient because it needs no AWS-compatible backend.
- **Framing.** Outer body is `application/json` with SNS fields (`Type`, `MessageId`, `TopicArn`, `Message`, `Timestamp`, `Signature`, …). The inner `Message` string is the EventBridge envelope as JSON.
- **SNS headers.** `x-amz-sns-message-type`, `x-amz-sns-message-id`, and `x-amz-sns-topic-arn` are set so a subscriber written for real SNS can branch on them.
- **Signature.** `Signature` is the literal string `fmlocal-unsigned` — fmlocal does not implement SNS message signing. Listeners that validate signatures must be put in a development mode.
- **TopicArn.** Hardcoded to the placeholder `arn:aws:sns:local:000000000000:fmlocal` and not configurable. fmlocal is not a real SNS topic; the field is present only so consumers that inspect or log it see a well-formed value.
- **Success criteria.** HTTP status `<400`. Any `4xx` / `5xx` is treated as a failure (logged, not retried).
- **Config keys.** Required: `url`.

### SQS publishers

All SQS publishers call `SendMessage` directly on a configured SQS-compatible queue. The bundled Docker Compose stack uses `sqs_eventbridge` with ElasticMQ.

| Kind | Delivery simulated | SQS message body |
|---|---|---|
| `sqs_eventbridge` | EventBridge rule targeting SQS | EventBridge envelope as JSON |
| `sqs_sns` | SNS subscription with Raw Message Delivery disabled | SNS `Notification` JSON whose `Message` field is the EventBridge envelope as a JSON string |
| `sqs_sns_raw_delivery` | SNS subscription with Raw Message Delivery enabled | EventBridge envelope as JSON |

`sqs_sns` uses the same placeholder `TopicArn` and `Signature` as `sns_http`. See the [SQS publisher settings](../usage/config.md#sqs-publishers) for queue and endpoint configuration.

Delivery succeeds when `SendMessage` returns successfully.

## Fan-out and defaults

- **Multiple publishers per configuration.** When a matchmaking configuration lists several `notificationTargets`, the composition root wraps them in a fan-out publisher (`notification.Multi`). Each event is forwarded to every child; per-child errors are joined but do not short-circuit the fan-out.
- **No publisher configured.** A configuration with no `notificationTargets` gets `notification.Noop`: events are still recorded on the ticket, but delivery is silently skipped. This is also what tests use when they don't care about publication.
- **Cross-configuration isolation.** Publisher bindings are per configuration, so a stray consumer on one configuration's SQS queue never sees events from another configuration.

## Delivery semantics

- Publishing failures are logged and do not roll back ticket state. Clients should reconcile missing events with `DescribeMatchmaking`.
- Failed publishes are not retried. Each delivery attempt has a ten-second deadline.
- Events for one configuration are attempted in generation order. Each configuration has its own delivery queue. Delivery by SNS or SQS consumers can still be delayed or reordered.
- A command waits for its notifications to finish. Up to 64 batches per configuration can be in progress; further commands wait before changing state. This limit counts batches rather than bytes.
- Delivery uses ticket information captured when each event is generated. Later ticket updates and retention cleanup do not change the payload.
- On shutdown, queued notifications have up to five seconds to drain before delivery is cancelled.

## Configuration reference

YAML schema (`config.yaml`):

```yaml
matchmakingConfigurations:
  - name: default
    ruleSetName: 1v1
    notificationTargets: [localSQS, httpSink]   # publisher IDs; fan-out if >1

publishers:
  - id: localSQS
    kind: sqs_eventbridge
    enabled: true
    queueUrl: http://elasticmq:9324/000000000000/fmlocal-events
    awsEndpoint: http://elasticmq:9324
    awsRegion: us-east-1
    accessKey: x
    secretKey: x
    onlyEvents:                       # optional; allowlist of event names
      - MatchmakingSucceeded
      - MatchmakingFailed

  - id: httpSink
    kind: sns_http
    enabled: true
    url: http://host.docker.internal:9000/sns
```

To simulate an SNS subscription on the SQS queue, set the kind of `localSQS` to `sqs_sns` or `sqs_sns_raw_delivery`.

See [startup validation](../usage/config.md#startup-validation) for the constraints on publisher settings.

### Filtering events per publisher

`onlyEvents` is an optional allowlist of event names (from the catalog above) the publisher will emit. Omitted or empty means "forward everything" — unchanged from prior behavior. Typical use cases:

- An SQS consumer that only cares about terminal outcomes: `onlyEvents: [MatchmakingSucceeded, MatchmakingFailed, MatchmakingTimedOut, MatchmakingCancelled]`.
- A noisy HTTP sink used for lifecycle debugging that should skip per-player `AcceptMatch` spam: everything except `AcceptMatch`.

Filtering applies to every publisher kind. A dropped event is skipped silently.

## Inspecting events locally

If you run with `deploy/local/config.yaml`, every lifecycle transition lands in the `fmlocal-events` queue on ElasticMQ:

```sh
aws sqs receive-message \
  --endpoint-url http://localhost:9324 \
  --region us-east-1 \
  --queue-url http://localhost:9324/000000000000/fmlocal-events \
  --max-number-of-messages 10 \
  --wait-time-seconds 1
```

If you configured an `sns_http` publisher instead, run any local HTTP listener on the configured `url` and you will receive SNS-shaped POSTs whose `Message` field is the EventBridge envelope.

## Extending

A new publisher kind is a new adapter under `internal/infrastructure/notification/` that implements `ports.EventPublisher.Publish(ctx, mm.Event) error`. To make it usable from YAML, add a `PublisherKind` constant plus the required-field validation in `internal/system/configfile/loader.go`, and wire instantiation into `cmd/fmlocal/main.go:buildPublishers`. Prefer reusing `notification.Translator` so the `detail` payload shape stays identical across kinds.
