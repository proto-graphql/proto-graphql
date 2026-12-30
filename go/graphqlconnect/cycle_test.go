package graphqlconnect_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/proto-graphql/proto-graphql/go/graphqlconnect"
	cyclev1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/cycle/v1"
	"github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/cycle/v1/cyclev1connect"
	cyclev1graphqlconnect "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/cycle/v1/cyclev1graphqlconnect"
)

type cycleTestService struct {
	probe func(context.Context, *cyclev1.ProbeRequest) (*cyclev1.ProbeResponse, error)
}

func (s *cycleTestService) GetNode(context.Context, *cyclev1.GetNodeRequest) (*cyclev1.NodeA, error) {
	return &cyclev1.NodeA{}, nil
}

func (s *cycleTestService) GetHolder(context.Context, *cyclev1.GetHolderRequest) (*cyclev1.Holder, error) {
	return &cyclev1.Holder{
		Choice: &cyclev1.Choice{Value: &cyclev1.Choice_A{A: &cyclev1.NodeA{}}},
		First:  &cyclev1.NodeA{},
		Second: &cyclev1.NodeA{},
	}, nil
}

func (s *cycleTestService) Probe(ctx context.Context, req *cyclev1.ProbeRequest) (*cyclev1.ProbeResponse, error) {
	if s.probe != nil {
		return s.probe(ctx, req)
	}
	return &cyclev1.ProbeResponse{Value: "p"}, nil
}

func buildCycleHandler(t *testing.T, svc *cycleTestService) http.Handler {
	t.Helper()
	server := connect.NewServer()
	cyclev1connect.RegisterCycleServiceHandler(server, svc)
	h, err := graphqlconnect.NewHandler(server, cyclev1graphqlconnect.CycleServiceSubgraph, defaultOptions()...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return h
}

func TestFragmentHeavySelectionReturnsPromptly(t *testing.T) {
	const depth = 45
	var query strings.Builder
	query.WriteString("{ node { ...F0 } }\n")
	for i := 0; i < depth; i++ {
		fmt.Fprintf(&query, "fragment F%d on NodeA { x: b { a { ...F%d } } y: b { a { ...F%d } } }\n", i, i+1, i+1)
	}
	fmt.Fprintf(&query, "fragment F%d on NodeA { b { name } }\n", depth)

	h := buildCycleHandler(t, &cycleTestService{})
	body, err := jsonMarshal(map[string]any{"query": query.String()})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(rec, req)
		close(done)
	}()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		t.Fatal("query did not return within deadline")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var parsed struct {
		Data   map[string]any `json:"data"`
		Errors []any          `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}
	if len(parsed.Errors) != 0 {
		t.Fatalf("errors = %+v, want none", parsed.Errors)
	}
	node, ok := parsed.Data["node"].(map[string]any)
	if !ok {
		t.Fatalf("data.node = %#v, want object", parsed.Data["node"])
	}
	if len(node) != 2 || node["x"] != nil || node["y"] != nil {
		t.Fatalf("data.node = %#v, want x and y null", node)
	}
}

func TestCycleSelectionRunsConcurrently(t *testing.T) {
	run := func(t *testing.T, query string, variables any) {
		t.Helper()
		barrier := newTwoWayBarrier()
		svc := &cycleTestService{
			probe: func(context.Context, *cyclev1.ProbeRequest) (*cyclev1.ProbeResponse, error) {
				if err := barrier.wait(); err != nil {
					return nil, connect.NewError(connect.CodeUnavailable, err.Error())
				}
				return &cyclev1.ProbeResponse{Value: "p"}, nil
			},
		}
		h := buildCycleHandler(t, svc)
		resp := doGraphQL(t, h, query, variables, nil)
		assertJSONData(t, resp, `{"holder": {
			"a": {"probe": {"value": "p"}},
			"b": {"probe": {"value": "p"}}
		}}`)
	}

	t.Run("union member", func(t *testing.T) {
		run(t, `{ holder {
			a: choice { ... on NodeA { probe { value } } }
			b: choice { ... on NodeA { probe { value } } }
		} }`, nil)
	})

	t.Run("named fragment", func(t *testing.T) {
		run(t, `{ holder { a: first { ...NodeProbe } b: second { ...NodeProbe } } }
			fragment NodeProbe on NodeA { probe { value } }`, nil)
	})

	t.Run("include directive", func(t *testing.T) {
		run(t, `query($v: Boolean!) { holder {
			a: first { probe @include(if: $v) { value } }
			b: second { probe @include(if: $v) { value } }
		} }`, map[string]any{"v": true})
	})
}
