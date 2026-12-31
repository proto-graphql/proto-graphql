package graphqlconnect

import (
	"encoding/json"
	"testing"
)

func TestGraphQLIntValueConversion(t *testing.T) {
	if got, err := graphqlIntValue(json.Number("5")); err != nil || got != 5 {
		t.Fatalf("graphqlIntValue(5) = %d, %v", got, err)
	}
	if got, err := graphqlIntValue(json.Number("1e2")); err != nil || got != 100 {
		t.Fatalf("graphqlIntValue(1e2) = %d, %v", got, err)
	}
	if _, err := graphqlIntValue("5"); err == nil {
		t.Fatal("graphqlIntValue accepted a string")
	}
	for _, bad := range []json.Number{"1.5", "1e-1", "2147483648", "abc"} {
		if _, err := graphqlIntValue(bad); err == nil {
			t.Fatalf("graphqlIntValue(%q) succeeded", bad)
		}
	}
}

func TestJSONIntegerString(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"0", "0", true},
		{"-0", "0", true},
		{"1.00", "1", true},
		{"1e2", "100", true},
		{"1.5e1", "15", true},
		{"001", "1", true},
		{"1.5", "", false},
		{"1e-1", "", false},
		{"0e-2", "0", true},
		{"-12.30e1", "-123", true},
	}
	for _, tc := range cases {
		got, err := jsonIntegerString(tc.in)
		if tc.ok {
			if err != nil || got != tc.want {
				t.Fatalf("jsonIntegerString(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
			}
		} else if err == nil {
			t.Fatalf("jsonIntegerString(%q) = %q, want error", tc.in, got)
		}
	}
}
