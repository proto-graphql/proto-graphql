package graphqlconnect_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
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
	probe  func(context.Context, *cyclev1.ProbeRequest) (*cyclev1.ProbeResponse, error)
	probeB func(context.Context, *cyclev1.ProbeRequest) (*cyclev1.ProbeResponse, error)
	node   func(context.Context, *cyclev1.GetNodeRequest) (*cyclev1.NodeA, error)
	holder func(context.Context, *cyclev1.GetHolderRequest) (*cyclev1.Holder, error)
}

func (s *cycleTestService) GetNode(ctx context.Context, req *cyclev1.GetNodeRequest) (*cyclev1.NodeA, error) {
	if s.node != nil {
		return s.node(ctx, req)
	}
	return &cyclev1.NodeA{}, nil
}

func (s *cycleTestService) GetHolder(ctx context.Context, req *cyclev1.GetHolderRequest) (*cyclev1.Holder, error) {
	if s.holder != nil {
		return s.holder(ctx, req)
	}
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

func (s *cycleTestService) ProbeB(ctx context.Context, req *cyclev1.ProbeRequest) (*cyclev1.ProbeResponse, error) {
	if s.probeB != nil {
		return s.probeB(ctx, req)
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

func runCycleQueryWithDeadline(t *testing.T, h http.Handler, query string) map[string]any {
	t.Helper()
	body, err := jsonMarshal(map[string]any{"query": query})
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
	return parsed.Data
}

func TestFragmentHeavySelectionReturnsPromptly(t *testing.T) {
	const depth = 45
	var query strings.Builder
	query.WriteString("{ node { ...F0 } }\n")
	for i := 0; i < depth; i++ {
		fmt.Fprintf(&query, "fragment F%d on NodeA { x: b { a { ...F%d } } y: b { a { ...F%d } } }\n", i, i+1, i+1)
	}
	fmt.Fprintf(&query, "fragment F%d on NodeA { b { name } }\n", depth)

	t.Run("null children", func(t *testing.T) {
		h := buildCycleHandler(t, &cycleTestService{})
		data := runCycleQueryWithDeadline(t, h, query.String())
		want := map[string]any{"node": map[string]any{"x": nil, "y": nil}}
		if !reflect.DeepEqual(data, want) {
			t.Fatalf("data = %#v, want %#v", data, want)
		}
	})

	t.Run("child instances", func(t *testing.T) {
		h := buildCycleHandler(t, &cycleTestService{
			node: func(context.Context, *cyclev1.GetNodeRequest) (*cyclev1.NodeA, error) {
				return &cyclev1.NodeA{B: &cyclev1.NodeB{}}, nil
			},
		})
		data := runCycleQueryWithDeadline(t, h, query.String())
		child := map[string]any{"a": nil}
		want := map[string]any{"node": map[string]any{"x": child, "y": child}}
		if !reflect.DeepEqual(data, want) {
			t.Fatalf("data = %#v, want %#v", data, want)
		}
	})
}

func TestCycleSelectionRunsConcurrently(t *testing.T) {
	barrierService := func(barrier *twoWayBarrier) *cycleTestService {
		return &cycleTestService{
			probe: func(context.Context, *cyclev1.ProbeRequest) (*cyclev1.ProbeResponse, error) {
				if err := barrier.wait(); err != nil {
					return nil, connect.NewError(connect.CodeUnavailable, err.Error())
				}
				return &cyclev1.ProbeResponse{Value: "p"}, nil
			},
		}
	}
	run := func(t *testing.T, svc *cycleTestService, query string, variables any, want any) {
		t.Helper()
		h := buildCycleHandler(t, svc)
		resp := doGraphQL(t, h, query, variables, nil)
		wantBytes, err := json.Marshal(want)
		if err != nil {
			t.Fatalf("marshal want: %v", err)
		}
		assertJSONData(t, resp, string(wantBytes))
	}
	probeOutput := map[string]any{"probe": map[string]any{"value": "p"}}
	holderOutput := map[string]any{"holder": map[string]any{"a": probeOutput, "b": probeOutput}}

	t.Run("union member", func(t *testing.T) {
		run(t, barrierService(newTwoWayBarrier()), `{ holder {
			a: choice { ... on NodeA { probe { value } } }
			b: choice { ... on NodeA { probe { value } } }
		} }`, nil, holderOutput)
	})

	t.Run("named fragment", func(t *testing.T) {
		run(t, barrierService(newTwoWayBarrier()), `{ holder { a: first { ...NodeProbe } b: second { ...NodeProbe } } }
			fragment NodeProbe on NodeA { probe { value } }`, nil, holderOutput)
	})

	t.Run("include directive", func(t *testing.T) {
		run(t, barrierService(newTwoWayBarrier()), `query($v: Boolean!) { holder {
			a: first { probe @include(if: $v) { value } }
			b: second { probe @include(if: $v) { value } }
		} }`, map[string]any{"v": true}, holderOutput)
	})

	t.Run("deep RPC in cyclic type", func(t *testing.T) {
		deepNode := func() *cyclev1.NodeA {
			return &cyclev1.NodeA{B: &cyclev1.NodeB{A: &cyclev1.NodeA{B: &cyclev1.NodeB{A: &cyclev1.NodeA{}}}}}
		}
		svc := barrierService(newTwoWayBarrier())
		svc.holder = func(context.Context, *cyclev1.GetHolderRequest) (*cyclev1.Holder, error) {
			return &cyclev1.Holder{First: deepNode(), Second: deepNode()}, nil
		}
		deepOutput := map[string]any{
			"b": map[string]any{
				"a": map[string]any{
					"b": map[string]any{
						"a": probeOutput,
					},
				},
			},
		}
		run(t, svc, `{ holder { a: first { ...D } b: second { ...D } } }
			fragment D on NodeA { b { a { b { a { probe { value } } } } } }`, nil,
			map[string]any{"holder": map[string]any{"a": deepOutput, "b": deepOutput}})
	})

	t.Run("merged field selections", func(t *testing.T) {
		svc := barrierService(newTwoWayBarrier())
		svc.holder = func(context.Context, *cyclev1.GetHolderRequest) (*cyclev1.Holder, error) {
			node := func() *cyclev1.NodeA {
				return &cyclev1.NodeA{B: &cyclev1.NodeB{Name: "n", A: &cyclev1.NodeA{}}}
			}
			return &cyclev1.Holder{First: node(), Second: node()}, nil
		}
		mergedOutput := map[string]any{"b": map[string]any{
			"name": "n",
			"a":    probeOutput,
		}}
		run(t, svc, `{ holder {
			a: first { b { name } b { a { probe { value } } } }
			b: second { b { name } b { a { probe { value } } } }
		} }`, nil, map[string]any{"holder": map[string]any{"a": mergedOutput, "b": mergedOutput}})
	})

	t.Run("include directive on fragment spread", func(t *testing.T) {
		run(t, barrierService(newTwoWayBarrier()), `query($v: Boolean!) { holder {
			a: first { ...NodeProbe @include(if: $v) }
			b: second { ...NodeProbe @include(if: $v) }
		} } fragment NodeProbe on NodeA { probe { value } }`, map[string]any{"v": true}, holderOutput)
	})

	t.Run("include directive on inline fragment", func(t *testing.T) {
		run(t, barrierService(newTwoWayBarrier()), `query($v: Boolean!) { holder {
			a: first { ... on NodeA @include(if: $v) { probe { value } } }
			b: second { ... on NodeA @include(if: $v) { probe { value } } }
		} }`, map[string]any{"v": true}, holderOutput)
	})

	t.Run("union member types share selection set", func(t *testing.T) {
		barrier := newTwoWayBarrier()
		svc := &cycleTestService{
			holder: func(context.Context, *cyclev1.GetHolderRequest) (*cyclev1.Holder, error) {
				return &cyclev1.Holder{
					Choice: &cyclev1.Choice{Value: &cyclev1.Choice_B{B: &cyclev1.NodeB{}}},
				}, nil
			},
			probeB: func(context.Context, *cyclev1.ProbeRequest) (*cyclev1.ProbeResponse, error) {
				if err := barrier.wait(); err != nil {
					return nil, connect.NewError(connect.CodeUnavailable, err.Error())
				}
				return &cyclev1.ProbeResponse{Value: "p"}, nil
			},
		}
		probeBOutput := map[string]any{"probeB": map[string]any{"value": "p"}}
		run(t, svc, `{ holder {
			a: choice { ... on NodeA { name } ... on NodeB { probeB { value } } }
			b: choice { ... on NodeA { name } ... on NodeB { probeB { value } } }
		} }`, nil, map[string]any{"holder": map[string]any{"a": probeBOutput, "b": probeBOutput}})
	})
}
