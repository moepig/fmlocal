package matchmaking_test

import (
	"testing"
	"time"

	mm "github.com/moepig/fmlocal/internal/domain/matchmaking"
	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"
)

type ticketEvent struct {
	name            string
	at              time.Time
	match           mm.MatchID
	reason, message string
}

type terminalEvent interface {
	mm.Event
	TicketID() mm.TicketID
	MatchID() mm.MatchID
	Reason() string
	Message() string
	RuleMetrics() []mm.RuleEvaluationMetric
}

func TestTicketStateMachine(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		start := time.Unix(1700000000, 0).UTC()
		now := start
		cfg := sampleConfig()
		id := mm.TicketID(rapid.StringMatching("[a-z]{1,8}").Draw(t, "ticket"))
		players := []mm.Player{{ID: "p1", Team: "red"}, {ID: "p2", Team: "blue"}}
		var ticket *mm.Ticket
		var err error
		var initialTeam string
		if rapid.Bool().Draw(t, "backfill") {
			ticket, err = mm.NewBackfillTicket(id, cfg, players, "session", start)
			initialTeam = "red"
		} else {
			ticket, err = mm.NewTicket(id, cfg, players, start)
		}
		require.NoError(t, err)
		metrics := []mm.RuleEvaluationMetric{{RuleName: "skill", PassedCount: rapid.IntRange(1, 100).Draw(t, "passed")}}
		ticket.SetRuleMetrics(metrics)

		status := mm.StatusQueued
		var end time.Time
		var match mm.MatchID
		var reason, message string
		var requested bool
		team := initialTeam
		decisions := map[mm.PlayerID]bool{}
		pending := []ticketEvent{{name: mm.EventNameMatchmakingSearching, at: start}}

		pull := func(t *rapid.T) {
			events := ticket.PullEvents()
			require.Len(t, events, len(pending))
			for i, want := range pending {
				e := events[i]
				require.Equal(t, cfg.Name, e.ConfigurationName())
				require.Equal(t, want.at, e.OccurredAt())
				require.Equal(t, want.name, e.EventName())
				if search, ok := e.(mm.EventTicketSearchingStarted); ok {
					require.Equal(t, id, search.TicketID())
					continue
				}
				terminal, ok := e.(terminalEvent)
				require.True(t, ok)
				require.Equal(t, id, terminal.TicketID())
				require.Equal(t, want.match, terminal.MatchID())
				require.Equal(t, want.reason, terminal.Reason())
				require.Equal(t, want.message, terminal.Message())
				require.Equal(t, metrics, terminal.RuleMetrics())
			}
			pending = nil
			require.Empty(t, ticket.PullEvents())
		}

		waiting := func() bool {
			return status == mm.StatusQueued || status == mm.StatusSearching || status == mm.StatusRequiresAcceptance
		}
		transition := func(next mm.TicketStatus, allowed bool, err error) bool {
			if !allowed && status != next {
				require.ErrorIs(t, err, mm.ErrInvalidTransition)
				return false
			}
			require.NoError(t, err)
			status = next
			return true
		}
		finish := func(next mm.TicketStatus, allowed bool, err error, name, r, msg string) {
			if transition(next, allowed, err) {
				end, reason, message = now, r, msg
				pending = append(pending, ticketEvent{name, now, match, r, msg})
			}
		}
		t.Repeat(map[string]func(*rapid.T){
			"": func(t *rapid.T) {
				require.Equal(t, status, ticket.Status())
				require.Equal(t, !end.IsZero(), ticket.Status().IsTerminal())
				require.Equal(t, start, ticket.StartTime())
				require.Equal(t, end, ticket.EndTime())
				require.Equal(t, match, ticket.MatchID())
				require.Equal(t, requested, ticket.CancelRequestedByAPI())
				require.Equal(t, reason, ticket.StatusReason())
				require.Equal(t, message, ticket.StatusMessage())
				require.Equal(t, decisions, ticket.PlayerAcceptances())
				require.Equal(t, team, ticket.PlayerTeam("p1"))
				now = now.Add(time.Second)
			},
			"pull":    pull,
			"request": func(*rapid.T) { ticket.RequestCancel(); requested = true },
			"observe": func(t *rapid.T) {
				if status != mm.StatusQueued && status != mm.StatusSearching {
					t.Skip()
				}
				ticket.ObserveSearching()
				status = mm.StatusSearching
			},
			"propose": func(t *rapid.T) {
				m := rapid.SampledFrom([]mm.MatchID{"m1", "m2"}).Draw(t, "proposal")
				if transition(mm.StatusRequiresAcceptance, waiting(), ticket.AssignToProposal(m, now)) {
					match, reason = m, ""
					ticket.SetPlayerTeams(map[string]string{"p1": "red_1"})
					team = "red_1"
				}
			},
			"respond": func(t *rapid.T) {
				p := rapid.SampledFrom([]mm.PlayerID{"p1", "p2", "unknown"}).Draw(t, "player")
				accept := rapid.Bool().Draw(t, "accept")
				err := ticket.RecordPlayerAcceptance(p, accept, now)
				switch {
				case status != mm.StatusRequiresAcceptance:
					require.ErrorIs(t, err, mm.ErrInvalidTransition)
				case p == "unknown":
					require.ErrorIs(t, err, mm.ErrPlayerNotInTicket)
				default:
					require.NoError(t, err)
					decisions[p] = accept
				}
			},
			"requeue": func(*rapid.T) {
				if transition(mm.StatusSearching, waiting(), ticket.ReturnToSearching("ACCEPTANCE_FAILED", now)) {
					match, reason, team = "", "ACCEPTANCE_FAILED", initialTeam
					clear(decisions)
					pending = append(pending, ticketEvent{name: mm.EventNameMatchmakingSearching, at: now})
				}
			},
			"place": func(t *rapid.T) {
				m := rapid.SampledFrom([]mm.MatchID{"", "m1", "m3"}).Draw(t, "match")
				if transition(mm.StatusPlacing, waiting(), ticket.MoveToPlacing(m, now)) && m != "" {
					match = m
				}
			},
			"complete": func(*rapid.T) {
				if transition(mm.StatusCompleted, status == mm.StatusPlacing, ticket.Complete(now)) {
					end = now
				}
			},
			"cancel": func(t *rapid.T) {
				var err error
				var msg string
				switch rapid.IntRange(0, 2).Draw(t, "cause") {
				case 0:
					err = ticket.MarkCancelledByAPI(now)
					msg = "Matchmaking stopped by client"
				case 1:
					err = ticket.MarkCancelledByAcceptanceFailure(now)
					msg = "A player failed to accept the proposed match"
				case 2:
					err = ticket.MarkCancelledBySuperseded(now)
					msg = "Superseded by a newer backfill request for the same game session"
				}
				finish(mm.StatusCancelled, waiting(), err, mm.EventNameMatchmakingCancelled, "Cancelled", msg)
			},
			"timeout": func(*rapid.T) {
				finish(mm.StatusTimedOut, waiting(), ticket.MarkTimedOut("timeout", "expired", now), mm.EventNameMatchmakingTimedOut, "timeout", "expired")
			},
			"fail": func(*rapid.T) {
				allowed := status == mm.StatusRequiresAcceptance || status == mm.StatusPlacing
				finish(mm.StatusFailed, allowed, ticket.MarkFailed("failed", "placement", now), mm.EventNameMatchmakingFailed, "failed", "placement")
			},
		})
		pull(t)
	})
}
