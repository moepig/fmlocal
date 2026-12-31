package matchmaking_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/moepig/flexi"
	"github.com/moepig/fmlocal/internal/app/defaults/idgen"
	"github.com/moepig/fmlocal/internal/app/defaults/sysclock"
	appmm "github.com/moepig/fmlocal/internal/app/matchmaking"
	"github.com/moepig/fmlocal/internal/app/ports"
	mm "github.com/moepig/fmlocal/internal/domain/matchmaking"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const skillRS = `{
  "name": "1v1",
  "ruleLanguageVersion": "1.0",
  "playerAttributes": [{"name": "skill", "type": "number", "default": 50}],
  "teams": [
    {"name": "red",  "minPlayers": 1, "maxPlayers": 1},
    {"name": "blue", "minPlayers": 1, "maxPlayers": 1}
  ]
}`

const skillRSAccept = `{
  "name": "1v1-accept",
  "ruleLanguageVersion": "1.0",
  "playerAttributes": [{"name": "skill", "type": "number", "default": 50}],
  "teams": [
    {"name": "red",  "minPlayers": 1, "maxPlayers": 1},
    {"name": "blue", "minPlayers": 1, "maxPlayers": 1}
  ],
  "acceptanceRequired": true,
  "acceptanceTimeoutSeconds": 30
}`

type capturePublisher struct {
	mu     sync.Mutex
	events []mm.Event
}

func (c *capturePublisher) Publish(_ context.Context, e mm.Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, e)
	return nil
}

func (c *capturePublisher) Names() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.events))
	for _, e := range c.events {
		out = append(out, e.EventName())
	}
	return out
}

func countName(names []string, want string) int {
	n := 0
	for _, name := range names {
		if name == want {
			n++
		}
	}
	return n
}

type harness struct {
	svc   *appmm.Service
	pub   *capturePublisher
	clock *sysclock.Fake
}

func setup(t *testing.T, ruleset string, acceptance bool) *harness {
	t.Helper()
	pub := &capturePublisher{}
	h := setupWithPublisher(t, ruleset, acceptance, pub)
	h.pub = pub
	return h
}

func setupWithPublisher(t *testing.T, ruleset string, acceptance bool, pub ports.EventPublisher) *harness {
	t.Helper()
	clk := sysclock.NewFake(time.Date(2026, 4, 18, 10, 0, 0, 0, time.UTC))
	cfg := mm.Configuration{
		Name:               "c1",
		RuleSetName:        "rs1",
		FlexMatchMode:      mm.FlexMatchModeStandalone,
		RequestTimeout:     60 * time.Second,
		AcceptanceRequired: acceptance,
		AcceptanceTimeout:  10 * time.Second,
	}
	rs := mm.RuleSet{Name: "rs1", Body: []byte(ruleset)}
	engine, err := appmm.BuildEngine(cfg, rs, flexi.WithClock(clk))
	require.NoError(t, err)
	resolver := appmm.NewStaticEngineResolver()
	resolver.Register(cfg.Name, engine)
	svc := &appmm.Service{
		Engines:    resolver,
		Publishers: map[mm.ConfigurationName]ports.EventPublisher{cfg.Name: pub},
		Clock:      clk,
		IDs:        idgen.NewSequence("ticket-"),
		MatchIDs:   idgen.NewSequence("match-"),
	}
	svc.LoadConfigurations([]mm.Configuration{cfg})
	svc.LoadRuleSets([]mm.RuleSet{rs})
	return &harness{svc: svc, clock: clk}
}

func TestService_StartEmitsSearching(t *testing.T) {
	h := setup(t, skillRS, false)
	ticket, err := h.svc.StartMatchmaking(context.Background(), appmm.StartMatchmakingCommand{
		ConfigurationName: "c1",
		Players:           []flexi.Player{{ID: "p1"}},
	})
	require.NoError(t, err)
	assert.Equal(t, mm.StatusQueued, ticket.Status())
	assert.Equal(t, []string{"MatchmakingSearching"}, h.pub.Names())
}

func TestService_TicketIDUniqueAcrossConfigurations(t *testing.T) {
	h := setup(t, skillRS, false)
	cfg, err := h.svc.GetConfiguration("c1")
	require.NoError(t, err)
	cfg.Name = "c2"
	rs, err := h.svc.GetRuleSet("rs1")
	require.NoError(t, err)
	engine, err := appmm.BuildEngine(cfg, rs, flexi.WithClock(h.clock))
	require.NoError(t, err)
	h.svc.Engines.(*appmm.StaticEngineResolver).Register(cfg.Name, engine)
	original, err := h.svc.GetConfiguration("c1")
	require.NoError(t, err)
	h.svc.LoadConfigurations([]mm.Configuration{original, cfg})

	ctx := context.Background()
	start := func(name mm.ConfigurationName) error {
		_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
			ConfigurationName: name, TicketID: "shared", Players: []flexi.Player{{ID: "p1"}},
		})
		return err
	}
	results := make(chan error, 2)
	for _, name := range []mm.ConfigurationName{"c1", "c2"} {
		go func() { results <- start(name) }()
	}
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("expected one success and one duplicate: %v, %v", first, second)
	}
	if first != nil {
		require.ErrorIs(t, first, mm.ErrTicketAlreadyExists)
	}
	if second != nil {
		require.ErrorIs(t, second, mm.ErrTicketAlreadyExists)
	}
	stored, err := h.svc.GetTicket("shared")
	require.NoError(t, err)
	require.Same(t, stored, h.svc.TicketsByConfiguration(stored.ConfigurationName())[0])
}

func TestService_TickCompletesMatch(t *testing.T) {
	h := setup(t, skillRS, false)
	ctx := context.Background()
	for _, id := range []mm.TicketID{"t1", "t2"} {
		_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
			ConfigurationName: "c1",
			TicketID:          id,
			Players:           []flexi.Player{{ID: string(id)}},
		})
		require.NoError(t, err)
	}
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	t1, _ := h.svc.GetTicket("t1")
	t2, _ := h.svc.GetTicket("t2")
	assert.Equal(t, mm.StatusCompleted, t1.Status())
	assert.Equal(t, mm.StatusCompleted, t2.Status())
	assert.Contains(t, h.pub.Names(), "MatchmakingSucceeded")
}

func TestService_AcceptanceFlow(t *testing.T) {
	h := setup(t, skillRSAccept, true)
	ctx := context.Background()
	for _, id := range []mm.TicketID{"t1", "t2"} {
		_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
			ConfigurationName: "c1",
			TicketID:          id,
			Players:           []flexi.Player{{ID: string(id)}},
		})
		require.NoError(t, err)
	}
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	t1, _ := h.svc.GetTicket("t1")
	assert.Equal(t, mm.StatusRequiresAcceptance, t1.Status())

	for _, id := range []mm.TicketID{"t1", "t2"} {
		require.NoError(t, h.svc.AcceptMatch(ctx, appmm.AcceptMatchCommand{
			TicketID:  id,
			PlayerIDs: []mm.PlayerID{mm.PlayerID(id)},
			Accepted:  true,
		}))
	}
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	t1, _ = h.svc.GetTicket("t1")
	assert.Equal(t, mm.StatusCompleted, t1.Status())
	names := h.pub.Names()
	assert.Contains(t, names, "PotentialMatchCreated")
	assert.Contains(t, names, "AcceptMatchCompleted")
	assert.Contains(t, names, "MatchmakingSucceeded")
}

func TestService_AcceptMatchValidatesWholeRequest(t *testing.T) {
	h := setup(t, skillRSAccept, true)
	ctx := context.Background()
	for _, id := range []mm.TicketID{"t1", "t2"} {
		_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
			ConfigurationName: "c1", TicketID: id, Players: []flexi.Player{{ID: string(id)}},
		})
		require.NoError(t, err)
	}
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	err := h.svc.AcceptMatch(ctx, appmm.AcceptMatchCommand{
		TicketID: "t1", PlayerIDs: []mm.PlayerID{"t1", "unknown"}, Accepted: true,
	})
	require.ErrorIs(t, err, mm.ErrPlayerNotInTicket)
	t1, err := h.svc.GetTicket("t1")
	require.NoError(t, err)
	assert.Empty(t, t1.PlayerAcceptances())
	require.NoError(t, h.svc.AcceptMatch(ctx, appmm.AcceptMatchCommand{
		TicketID: "t2", PlayerIDs: []mm.PlayerID{"t2"}, Accepted: true,
	}))
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	assert.Equal(t, mm.StatusRequiresAcceptance, t1.Status())
}

func TestService_RejectFailsMatch(t *testing.T) {
	h := setup(t, skillRSAccept, true)
	ctx := context.Background()
	for _, id := range []mm.TicketID{"t1", "t2"} {
		_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
			ConfigurationName: "c1",
			TicketID:          id,
			Players:           []flexi.Player{{ID: string(id)}},
		})
		require.NoError(t, err)
	}
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	require.NoError(t, h.svc.AcceptMatch(ctx, appmm.AcceptMatchCommand{
		TicketID:  "t1",
		PlayerIDs: []mm.PlayerID{"t1"},
		Accepted:  false,
	}))
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	t1, _ := h.svc.GetTicket("t1")
	// Neither player accepted, so both tickets are cancelled (t1 because its
	// player rejected; t2 because it never accepted). AWS emits
	// MatchmakingCancelled — not MatchmakingFailed — for an acceptance failure,
	// and AcceptMatchCompleted carries acceptance=Rejected.
	assert.Equal(t, mm.StatusCancelled, t1.Status())
	assert.Contains(t, h.pub.Names(), "MatchmakingCancelled")
	assert.NotContains(t, h.pub.Names(), "MatchmakingFailed")
}

// TestService_RejectReQueuesAcceptingTicket covers the AWS behavior that a
// ticket whose players all accepted is returned to the pool (re-emitting
// MatchmakingSearching) when a sibling rejects, while only the rejecting ticket
// is cancelled.
func TestService_RejectReQueuesAcceptingTicket(t *testing.T) {
	h := setup(t, skillRSAccept, true)
	ctx := context.Background()
	for _, id := range []mm.TicketID{"t1", "t2"} {
		_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
			ConfigurationName: "c1",
			TicketID:          id,
			Players:           []flexi.Player{{ID: string(id)}},
		})
		require.NoError(t, err)
	}
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	// t1 accepts, t2 rejects.
	require.NoError(t, h.svc.AcceptMatch(ctx, appmm.AcceptMatchCommand{
		TicketID: "t1", PlayerIDs: []mm.PlayerID{"t1"}, Accepted: true,
	}))
	require.NoError(t, h.svc.AcceptMatch(ctx, appmm.AcceptMatchCommand{
		TicketID: "t2", PlayerIDs: []mm.PlayerID{"t2"}, Accepted: false,
	}))
	require.NoError(t, h.svc.Tick(ctx, "c1"))

	t1, _ := h.svc.GetTicket("t1")
	t2, _ := h.svc.GetTicket("t2")
	// t1 accepted → returned to the pool; t2 rejected → cancelled.
	assert.Equal(t, mm.StatusSearching, t1.Status())
	assert.Equal(t, mm.StatusCancelled, t2.Status())
	// The re-queued ticket carries the engine's status reason, which
	// DescribeMatchmaking surfaces as MatchmakingTicket.StatusReason.
	assert.Equal(t, "ACCEPTANCE_FAILED", t1.StatusReason())
	// Two initial MatchmakingSearching (t1, t2) plus t1's re-queue re-emit = 3;
	// t2's cancel emits MatchmakingCancelled; AcceptMatchCompleted reports the
	// rejection once.
	names := h.pub.Names()
	assert.Equal(t, 3, countName(names, "MatchmakingSearching"))
	assert.Contains(t, names, "AcceptMatchCompleted")
	assert.Contains(t, names, "MatchmakingCancelled")
	assert.NotContains(t, names, "MatchmakingFailed")
}

func TestService_ImmediateRematchClearsOldProposal(t *testing.T) {
	h := setup(t, skillRSAccept, true)
	ctx := context.Background()
	for _, id := range []mm.TicketID{"t1", "t2"} {
		_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
			ConfigurationName: "c1", TicketID: id, Players: []flexi.Player{{ID: string(id)}},
		})
		require.NoError(t, err)
	}
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	t1, err := h.svc.GetTicket("t1")
	require.NoError(t, err)
	oldMatch := t1.MatchID()
	require.NoError(t, h.svc.AcceptMatch(ctx, appmm.AcceptMatchCommand{TicketID: "t1", PlayerIDs: []mm.PlayerID{"t1"}, Accepted: true}))
	require.NoError(t, h.svc.AcceptMatch(ctx, appmm.AcceptMatchCommand{TicketID: "t2", PlayerIDs: []mm.PlayerID{"t2"}, Accepted: false}))
	_, err = h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
		ConfigurationName: "c1", TicketID: "t3", Players: []flexi.Player{{ID: "t3"}},
	})
	require.NoError(t, err)
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	t3, err := h.svc.GetTicket("t3")
	require.NoError(t, err)
	assert.NotEqual(t, oldMatch, t1.MatchID())
	assert.Equal(t, t1.MatchID(), t3.MatchID())
	assert.Empty(t, t1.PlayerAcceptances())
	assert.Equal(t, mm.StatusRequiresAcceptance, t1.Status())
}

func TestService_AcceptanceDeadlineRematchesImmediately(t *testing.T) {
	h := setup(t, skillRSAccept, true)
	ctx := context.Background()
	for _, id := range []mm.TicketID{"t1", "t2"} {
		_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
			ConfigurationName: "c1", TicketID: id, Players: []flexi.Player{{ID: string(id)}},
		})
		require.NoError(t, err)
	}
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	t1, err := h.svc.GetTicket("t1")
	require.NoError(t, err)
	oldMatch := t1.MatchID()
	require.NoError(t, h.svc.AcceptMatch(ctx, appmm.AcceptMatchCommand{TicketID: "t1", PlayerIDs: []mm.PlayerID{"t1"}, Accepted: true}))
	_, err = h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
		ConfigurationName: "c1", TicketID: "t3", Players: []flexi.Player{{ID: "t3"}},
	})
	require.NoError(t, err)
	h.clock.Advance(11 * time.Second)
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	t3, err := h.svc.GetTicket("t3")
	require.NoError(t, err)
	assert.NotEqual(t, oldMatch, t1.MatchID())
	assert.Equal(t, t1.MatchID(), t3.MatchID())
	assert.Empty(t, t1.PlayerAcceptances())
}

func TestService_AcceptanceTimeout(t *testing.T) {
	h := setup(t, skillRSAccept, true)
	ctx := context.Background()
	for _, id := range []mm.TicketID{"t1", "t2"} {
		_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
			ConfigurationName: "c1",
			TicketID:          id,
			Players:           []flexi.Player{{ID: string(id)}},
		})
		require.NoError(t, err)
	}
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	h.clock.Advance(31 * time.Second)
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	t1, _ := h.svc.GetTicket("t1")
	// No player accepted before the acceptance timeout elapsed: AWS reserves
	// TIMED_OUT for the request-level timeout and cancels acceptance failures,
	// so the tickets end CANCELLED and AcceptMatchCompleted reports TimedOut.
	assert.Equal(t, mm.StatusCancelled, t1.Status())
	assert.Contains(t, h.pub.Names(), "MatchmakingCancelled")
	assert.NotContains(t, h.pub.Names(), "MatchmakingTimedOut")
}

func TestService_AcceptMatchAfterDeadlineDoesNotRecordDecision(t *testing.T) {
	h := setup(t, skillRSAccept, true)
	ctx := context.Background()
	for _, id := range []mm.TicketID{"t1", "t2"} {
		_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
			ConfigurationName: "c1",
			TicketID:          id,
			Players:           []flexi.Player{{ID: string(id)}},
		})
		require.NoError(t, err)
	}
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	h.clock.Advance(10 * time.Second)
	err := h.svc.AcceptMatch(ctx, appmm.AcceptMatchCommand{
		TicketID: "t1", PlayerIDs: []mm.PlayerID{"t1"}, Accepted: true,
	})
	assert.ErrorIs(t, err, mm.ErrProposalNotFound)
	ticket, err := h.svc.GetTicket("t1")
	require.NoError(t, err)
	assert.Empty(t, ticket.PlayerAcceptances())
	assert.NotContains(t, h.pub.Names(), "AcceptMatch")
}

func TestService_StopMatchmaking(t *testing.T) {
	h := setup(t, skillRS, false)
	ctx := context.Background()
	_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
		ConfigurationName: "c1",
		TicketID:          "solo",
		Players:           []flexi.Player{{ID: "p1"}},
	})
	require.NoError(t, err)
	require.NoError(t, h.svc.StopMatchmaking(ctx, appmm.StopMatchmakingCommand{TicketID: "solo"}))
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	tk, _ := h.svc.GetTicket("solo")
	assert.Equal(t, mm.StatusCancelled, tk.Status())
	assert.Contains(t, h.pub.Names(), "MatchmakingCancelled")
}

func TestService_RequestTimeout(t *testing.T) {
	h := setupBuilt(t, skillRS, mm.Configuration{
		Name: "c1", RuleSetName: "rs1", FlexMatchMode: mm.FlexMatchModeStandalone, RequestTimeout: 5 * time.Second,
	})
	ctx := context.Background()
	_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
		ConfigurationName: "c1",
		TicketID:          "solo",
		Players:           []flexi.Player{{ID: "p1"}},
	})
	require.NoError(t, err)
	h.clock.Advance(6 * time.Second)
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	tk, _ := h.svc.GetTicket("solo")
	assert.Equal(t, mm.StatusTimedOut, tk.Status())
	assert.Contains(t, h.pub.Names(), "MatchmakingTimedOut")
}

func TestService_StopBeforeDeadlineStaysCancelled(t *testing.T) {
	h := setup(t, skillRS, false)
	ctx := context.Background()
	_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
		ConfigurationName: "c1", TicketID: "solo", Players: []flexi.Player{{ID: "p1"}},
	})
	require.NoError(t, err)
	h.clock.Advance(59 * time.Second)
	require.NoError(t, h.svc.StopMatchmaking(ctx, appmm.StopMatchmakingCommand{TicketID: "solo"}))
	h.clock.Advance(2 * time.Second)
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	ticket, err := h.svc.GetTicket("solo")
	require.NoError(t, err)
	assert.Equal(t, mm.StatusCancelled, ticket.Status())
	assert.NotContains(t, h.pub.Names(), "MatchmakingTimedOut")
	assert.Empty(t, h.svc.ActiveTicketIDsByConfiguration("c1"))
	assert.Zero(t, h.svc.ActiveTicketCountByConfiguration("c1"))
}

func TestService_TerminalTicketsAreEvictedAfterRetention(t *testing.T) {
	h := setup(t, skillRS, false)
	h.svc.TicketRetention = time.Minute
	ctx := context.Background()
	_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
		ConfigurationName: "c1",
		TicketID:          "solo",
		Players:           []flexi.Player{{ID: "p1"}},
	})
	require.NoError(t, err)
	require.NoError(t, h.svc.StopMatchmaking(ctx, appmm.StopMatchmakingCommand{TicketID: "solo"}))
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	tk, err := h.svc.GetTicket("solo")
	require.NoError(t, err)
	require.Equal(t, mm.StatusCancelled, tk.Status())

	// Still described while within the retention window.
	h.clock.Advance(30 * time.Second)
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	_, err = h.svc.GetTicket("solo")
	require.NoError(t, err)

	// Gone once the retention window has elapsed, on both sides: the engine
	// retains a spent ticket's status and rule metrics until evicted, so an
	// expired ticket that only fmlocal forgot would still leak there.
	h.clock.Advance(31 * time.Second)
	require.NoError(t, h.svc.Tick(ctx, "c1"))
	_, err = h.svc.GetTicket("solo")
	assert.ErrorIs(t, err, mm.ErrTicketNotFound)
	assert.Empty(t, h.svc.TicketsByConfiguration("c1"))
	engine, err := h.svc.Engines.EngineFor("c1")
	require.NoError(t, err)
	_, err = engine.Status("solo")
	assert.ErrorIs(t, err, flexi.ErrUnknownTicket)
}

// Eviction is driven by the retention window alone: a ticket whose window has
// passed is dropped whatever the engine says about it, so a disagreement
// between the two sides cannot pin a ticket in memory for good.
func TestService_ExpiredTicketsAreDroppedWhateverTheEngineSays(t *testing.T) {
	cases := []struct {
		name string
		// arrange leaves a terminal ticket "ghost" in the service whose
		// eviction the engine will not carry out.
		arrange func(t *testing.T, h *harness, engine *flexi.Matchmaker)
		// engineKeepsTicket states whether the engine still holds the ticket
		// once eviction has run, which is what makes the refusal observable.
		engineKeepsTicket bool
	}{
		{
			// The engine no longer tracks it, so there is nothing to release.
			name: "engine has forgotten the ticket",
			arrange: func(t *testing.T, h *harness, engine *flexi.Matchmaker) {
				ctx := context.Background()
				_, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{
					ConfigurationName: "c1", TicketID: "ghost", Players: []flexi.Player{{ID: "p1"}},
				})
				require.NoError(t, err)
				require.NoError(t, h.svc.StopMatchmaking(ctx, appmm.StopMatchmakingCommand{TicketID: "ghost"}))
				require.NoError(t, h.svc.Tick(ctx, "c1"))
				require.NoError(t, engine.Evict("ghost"))
			},
		},
		{
			// The engine still holds the ticket as live and refuses to release
			// it, the disagreement this branch exists for.
			name: "engine refuses to release the ticket",
			arrange: func(t *testing.T, h *harness, engine *flexi.Matchmaker) {
				cfg, err := h.svc.GetConfiguration("c1")
				require.NoError(t, err)
				tk, err := mm.NewTicket("ghost", cfg, []mm.Player{{ID: "p1"}}, h.clock.Now())
				require.NoError(t, err)
				require.NoError(t, tk.MarkTimedOut("TimedOut", "Matchmaking timed out", h.clock.Now()))
				require.NoError(t, h.svc.SaveTicket(tk))
				require.NoError(t, engine.Enqueue(flexi.Ticket{ID: "ghost", Players: []flexi.Player{{ID: "p1"}}}))
			},
			engineKeepsTicket: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := setup(t, skillRS, false)
			// Short enough that the retention window closes while the engine's
			// own requestTimeout is still running.
			h.svc.TicketRetention = time.Second
			engine, err := h.svc.Engines.EngineFor("c1")
			require.NoError(t, err)
			tc.arrange(t, h, engine)

			h.clock.Advance(2 * time.Second)
			require.NoError(t, h.svc.Tick(context.Background(), "c1"))
			_, err = h.svc.GetTicket("ghost")
			assert.ErrorIs(t, err, mm.ErrTicketNotFound)
			assert.Empty(t, h.svc.TicketsByConfiguration("c1"))

			_, err = engine.Status("ghost")
			if tc.engineKeepsTicket {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, flexi.ErrUnknownTicket)
		})
	}
}

func TestService_DescribeConfigurations(t *testing.T) {
	h := setup(t, skillRS, false)
	ctx := context.Background()
	all, err := h.svc.DescribeConfigurations(ctx, appmm.DescribeConfigurationsQuery{})
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, mm.ConfigurationName("c1"), all[0].Name)

	filtered, err := h.svc.DescribeConfigurations(ctx, appmm.DescribeConfigurationsQuery{
		Names: []mm.ConfigurationName{"c1"},
	})
	require.NoError(t, err)
	require.Len(t, filtered, 1)

	none, err := h.svc.DescribeConfigurations(ctx, appmm.DescribeConfigurationsQuery{
		Names: []mm.ConfigurationName{"ghost"},
	})
	require.NoError(t, err)
	assert.Len(t, none, 0)

	byRS, err := h.svc.DescribeConfigurations(ctx, appmm.DescribeConfigurationsQuery{
		RuleSetName: "rs1",
	})
	require.NoError(t, err)
	require.Len(t, byRS, 1)
}

func TestService_DescribeRuleSets(t *testing.T) {
	h := setup(t, skillRS, false)
	ctx := context.Background()
	all, err := h.svc.DescribeRuleSets(ctx, appmm.DescribeRuleSetsQuery{})
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, mm.RuleSetName("rs1"), all[0].Name)

	filtered, err := h.svc.DescribeRuleSets(ctx, appmm.DescribeRuleSetsQuery{Names: []mm.RuleSetName{"rs1"}})
	require.NoError(t, err)
	require.Len(t, filtered, 1)

	none, err := h.svc.DescribeRuleSets(ctx, appmm.DescribeRuleSetsQuery{Names: []mm.RuleSetName{"ghost"}})
	require.NoError(t, err)
	assert.Len(t, none, 0)
}

func TestService_ValidateRuleSet(t *testing.T) {
	h := setup(t, skillRS, false)
	ctx := context.Background()
	require.NoError(t, h.svc.ValidateRuleSet(ctx, appmm.ValidateRuleSetCommand{Body: []byte(skillRS)}))
	require.Error(t, h.svc.ValidateRuleSet(ctx, appmm.ValidateRuleSetCommand{Body: []byte(`{}`)}))
}

func FuzzProposalDeadline(f *testing.F) {
	for _, delta := range []int16{-1, 0, 1} {
		f.Add(delta, true)
		f.Add(delta, false)
	}
	f.Fuzz(func(t *testing.T, delta int16, accepted bool) {
		h := setup(t, skillRSAccept, true)
		ctx := context.Background()
		start := func(id mm.TicketID) *mm.Ticket {
			ticket, err := h.svc.StartMatchmaking(ctx, appmm.StartMatchmakingCommand{ConfigurationName: "c1", TicketID: id, Players: []flexi.Player{{ID: string(id)}}})
			require.NoError(t, err)
			return ticket
		}
		one, two := start("one"), start("two")
		require.NoError(t, h.svc.Tick(ctx, "c1"))
		old := one.MatchID()
		require.NotEmpty(t, old)
		if accepted {
			require.NoError(t, h.svc.AcceptMatch(ctx, appmm.AcceptMatchCommand{TicketID: "one", PlayerIDs: []mm.PlayerID{"one"}, Accepted: true}))
		}
		three := start("three")
		h.clock.Advance(10*time.Second + time.Duration(delta)*time.Millisecond)
		require.NoError(t, h.svc.Tick(ctx, "c1"))
		if delta < 0 {
			require.Equal(t, old, one.MatchID())
			require.Equal(t, old, two.MatchID())
			require.Equal(t, mm.StatusRequiresAcceptance, one.Status())
			return
		}
		require.Equal(t, mm.StatusCancelled, two.Status())
		if !accepted {
			require.Equal(t, mm.StatusCancelled, one.Status())
			return
		}
		require.Equal(t, mm.StatusRequiresAcceptance, one.Status())
		require.NotEmpty(t, one.MatchID())
		require.NotEqual(t, old, one.MatchID())
		require.Equal(t, one.MatchID(), three.MatchID())
		require.Empty(t, one.PlayerAcceptances())
	})
}
