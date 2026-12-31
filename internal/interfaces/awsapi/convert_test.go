package awsapi

import (
	"encoding/json"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/moepig/flexi"
	mm "github.com/moepig/fmlocal/internal/domain/matchmaking"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmptyCollectionAttributesRoundTrip(t *testing.T) {
	for _, input := range []string{
		`{"SL":[]}`,
		`{"SDM":{}}`,
		`{"SL":null}`,
	} {
		var value AttributeValue
		require.NoError(t, json.Unmarshal([]byte(input), &value))
		attrs := attributesFromDTO(map[string]AttributeValue{"attr": value})
		if input == `{"SL":null}` {
			assert.NotContains(t, attrs, "attr")
			continue
		}
		result := attributesToDTO(attrs)["attr"]
		encoded, err := json.Marshal(result)
		require.NoError(t, err)
		assert.JSONEq(t, input, string(encoded))
		cbor, err := encodeCBOR(result)
		require.NoError(t, err)
		decoded, err := cborBodyToJSON(cbor)
		require.NoError(t, err)
		assert.JSONEq(t, input, string(decoded))
	}
}

func TestPlayersFromDTO_AllAttributeKinds(t *testing.T) {
	n := 42.0
	s := "hello"
	list := []string{"a", "b"}
	values := map[string]float64{"x": 1.0}
	in := []Player{
		{
			PlayerID:    "p1",
			LatencyInMs: map[string]int{"us-east-1": 50},
			PlayerAttributes: map[string]AttributeValue{
				"num":  {N: &n},
				"str":  {S: &s},
				"list": {SL: &list},
				"map":  {SDM: &values},
			},
		},
	}
	out := playersFromDTO(in)
	require.Len(t, out, 1)
	p := out[0]
	assert.Equal(t, "p1", p.ID)
	assert.Equal(t, 50, p.Latencies["us-east-1"])
	assert.Equal(t, flexi.AttrNumber, p.Attributes["num"].Kind)
	assert.Equal(t, 42.0, p.Attributes["num"].N)
	assert.Equal(t, flexi.AttrString, p.Attributes["str"].Kind)
	assert.Equal(t, "hello", p.Attributes["str"].S)
	assert.Equal(t, flexi.AttrStringList, p.Attributes["list"].Kind)
	assert.Equal(t, []string{"a", "b"}, p.Attributes["list"].SL)
	assert.Equal(t, flexi.AttrStringNumberMap, p.Attributes["map"].Kind)
	assert.Equal(t, 1.0, p.Attributes["map"].SDM["x"])
}

func TestAttributesToDTO_AllKinds(t *testing.T) {
	attrs := flexi.Attributes{
		"n":   flexi.Number(3.14),
		"s":   flexi.String("hi"),
		"sl":  flexi.StringList("x", "y"),
		"sdm": flexi.StringNumberMap(map[string]float64{"k": 9.0}),
	}
	dtos := attributesToDTO(attrs)
	require.NotNil(t, dtos["n"].N)
	assert.InEpsilon(t, 3.14, *dtos["n"].N, 1e-9)
	require.NotNil(t, dtos["s"].S)
	assert.Equal(t, "hi", *dtos["s"].S)
	assert.Equal(t, []string{"x", "y"}, *dtos["sl"].SL)
	assert.Equal(t, 9.0, (*dtos["sdm"].SDM)["k"])
}

func TestTicketToDTO_CompletedCarriesTeamAssignments(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	cfg := mm.Configuration{Name: "c1", ARN: "arn:cfg", FlexMatchMode: mm.FlexMatchModeStandalone}
	tk, err := mm.NewTicket("t1", cfg, []mm.Player{{ID: "p1"}, {ID: "p2"}}, now)
	require.NoError(t, err)

	// Before any match, no team is assigned (field stays absent).
	require.Empty(t, ticketToDTO(tk).Players[0].Team)

	// Drive the ticket to COMPLETED with team assignments, mirroring a match.
	require.NoError(t, tk.AssignToProposal("m-1", now))
	tk.SetPlayerTeams(map[string]string{"p1": "red", "p2": "blue"})
	require.NoError(t, tk.MoveToPlacing("m-1", now))
	require.NoError(t, tk.Complete(now))

	dto := ticketToDTO(tk)
	require.Equal(t, "COMPLETED", dto.Status)
	teams := map[string]string{}
	for _, p := range dto.Players {
		teams[p.PlayerID] = p.Team
	}
	// AWS includes the resulting team on each player of a COMPLETED ticket.
	assert.Equal(t, "red", teams["p1"])
	assert.Equal(t, "blue", teams["p2"])
}

func TestConfigurationToDTO(t *testing.T) {
	cfg := mm.Configuration{
		Name:                  "c1",
		ARN:                   "arn:aws:gamelift:us-east-1:000000000000:matchmakingconfiguration/c1",
		RuleSetName:           "rs1",
		RuleSetARN:            "arn:aws:gamelift:us-east-1:000000000000:matchmakingruleset/rs1",
		RequestTimeout:        60e9, // 60s in nanoseconds
		AcceptanceRequired:    true,
		AcceptanceTimeout:     10e9,
		BackfillMode:          mm.BackfillManual,
		FlexMatchMode:         mm.FlexMatchModeStandalone,
		NotificationTargetIDs: []string{"sink1", "sink2"},
	}
	dto := configurationToDTO(cfg)
	assert.Equal(t, "c1", dto.Name)
	assert.Equal(t, cfg.ARN, dto.ConfigurationARN)
	assert.Equal(t, "rs1", dto.RuleSetName)
	assert.Equal(t, 60, dto.RequestTimeoutSeconds)
	assert.True(t, dto.AcceptanceRequired)
	assert.Equal(t, 10, dto.AcceptanceTimeoutSeconds)
	assert.Equal(t, "MANUAL", dto.BackfillMode)
	assert.Equal(t, "STANDALONE", dto.FlexMatchMode)
	// NotificationTarget holds only the first ID (mirrors AWS's single-target field).
	assert.Equal(t, "sink1", dto.NotificationTarget)
}

func TestTranslateDomainError_Coverage(t *testing.T) {
	cases := []struct {
		err      error
		wantType string
	}{
		{mm.ErrTicketNotFound, "NotFoundException"},
		{mm.ErrConfigurationNotFound, "NotFoundException"},
		{mm.ErrRuleSetNotFound, "NotFoundException"},
		{mm.ErrTicketAlreadyExists, "InvalidRequestException"},
		{mm.ErrPlayerNotInTicket, "InvalidRequestException"},
		{mm.ErrProposalNotFound, "InvalidRequestException"},
		{mm.ErrInvalidTransition, "InvalidRequestException"},
		{mm.ErrInvalidRuleSet, "InvalidRequestException"},
		{mm.ErrInvalidRequest, "InvalidRequestException"},
		{mm.ErrBackfillInProgress, "InvalidRequestException"},
	}
	for _, tc := range cases {
		apiErr := translateDomainError(tc.err)
		require.NotNil(t, apiErr, "%v", tc.err)
		assert.Equal(t, tc.wantType, apiErr.TypeName, "error: %v", tc.err)
	}
	// Unknown error maps to InternalServiceException.
	unknown := &struct{ error }{nil}
	_ = unknown
	apiErr := translateDomainError(assert.AnError)
	assert.Equal(t, "InternalServiceException", apiErr.TypeName)
}

func FuzzAttributeProtocols(f *testing.F) {
	f.Add("", int32(0), true)
	f.Add("地域😀", int32(-17), false)
	f.Fuzz(func(t *testing.T, s string, n int32, empty bool) {
		if len(s) > 256 || !utf8.ValidString(s) {
			return
		}
		number := float64(n) / 4
		list := []string{s, "", s}
		values := map[string]float64{s: number}
		if empty {
			list = []string{}
			values = map[string]float64{}
		}
		want := map[string]AttributeValue{"s": {S: &s}, "n": {N: &number}, "list": {SL: &list}, "map": {SDM: &values}}
		raw, err := json.Marshal(want)
		require.NoError(t, err)
		encoded, err := encodeCBOR(want)
		require.NoError(t, err)
		converted, err := cborBodyToJSON(encoded)
		require.NoError(t, err)
		for _, body := range [][]byte{raw, converted} {
			var dto map[string]AttributeValue
			require.NoError(t, json.Unmarshal(body, &dto))
			require.Equal(t, want, attributesToDTO(attributesFromDTO(dto)))
		}
	})
}
