package awsapi

import (
	"math"
	"strconv"
	"testing"

	smithycbor "github.com/aws/smithy-go/encoding/cbor"
)

func TestEncodeCBORPointerValues(t *testing.T) {
	zero := float64(0)
	empty := ""
	falseValue := false
	data, err := encodeCBOR(struct {
		N       *float64 `json:"N,omitempty"`
		S       *string  `json:"S,omitempty"`
		Enabled *bool    `json:"Enabled,omitempty"`
		Omitted *bool    `json:"Omitted,omitempty"`
		Null    *bool    `json:"Null"`
	}{N: &zero, S: &empty, Enabled: &falseValue})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := smithycbor.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	m, ok := decoded.(smithycbor.Map)
	if !ok {
		t.Fatalf("decoded type = %T", decoded)
	}
	if m["N"] != smithycbor.Float64(0) || m["S"] != smithycbor.String("") || m["Enabled"] != smithycbor.Bool(false) {
		t.Fatalf("pointer values lost: %#v", m)
	}
	if _, ok := m["Omitted"]; ok {
		t.Fatalf("nil omitempty pointer present: %#v", m)
	}
	if _, ok := m["Null"].(*smithycbor.Nil); !ok {
		t.Fatalf("nil pointer without omitempty = %T", m["Null"])
	}
}

func TestCBORIntegerToJSON(t *testing.T) {
	for _, tc := range []struct {
		wire []byte
		want string
	}{
		{[]byte{0x20}, "-1"},
		{[]byte{0x38, 0x63}, "-100"},
		{[]byte{0x1b, 0, 0x20, 0, 0, 0, 0, 0, 1}, "9007199254740993"},
		{[]byte{0x1b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, "18446744073709551615"},
		{[]byte{0x3b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, "-18446744073709551616"},
	} {
		got, err := cborBodyToJSON(tc.wire)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tc.want {
			t.Errorf("CBOR %x produced JSON %s, want %s", tc.wire, got, tc.want)
		}
	}
}

func FuzzCBORSignedInteger(f *testing.F) {
	for _, n := range []int64{math.MinInt64, -25, -24, -1, 0, 1, 1<<53 + 1, math.MaxInt64} {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, n int64) {
		wire, err := encodeCBOR(n)
		if err != nil {
			t.Fatal(err)
		}
		value, err := smithycbor.Decode(wire)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := smithycbor.AsInt64(value); err != nil || got != n {
			t.Fatalf("SDK decoded %x as %d, want %d (err %v)", wire, got, n, err)
		}
		body, err := cborBodyToJSON(wire)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != strconv.FormatInt(n, 10) {
			t.Fatalf("JSON = %s, want %d", body, n)
		}
	})
}
