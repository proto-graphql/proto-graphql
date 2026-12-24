package graphqlconnect_test

import (
	"testing"

	itemsv1 "github.com/proto-graphql/proto-graphql/go/internal/testproto/gen/items/v1"
)

func assertPickRequest(t *testing.T, req *itemsv1.PickItemRequest, member string) {
	t.Helper()
	switch member {
	case "text":
		if req.GetText() != "hello" {
			t.Fatalf("text = %q, want hello", req.GetText())
		}
		if req.GetStatus() != itemsv1.Status_STATUS_UNSPECIFIED || req.GetDetail() != nil {
			t.Fatalf("request has unexpected members set: %+v", req)
		}
	case "status":
		if req.GetStatus() != itemsv1.Status_STATUS_OPEN {
			t.Fatalf("status = %v, want OPEN", req.GetStatus())
		}
		if req.GetText() != "" || req.GetDetail() != nil {
			t.Fatalf("request has unexpected members set: %+v", req)
		}
	case "detail":
		if req.GetDetail().GetNote() != "note" {
			t.Fatalf("detail = %v, want note", req.GetDetail())
		}
		if req.GetText() != "" || req.GetStatus() != itemsv1.Status_STATUS_UNSPECIFIED {
			t.Fatalf("request has unexpected members set: %+v", req)
		}
	default:
		t.Fatalf("unknown member %q", member)
	}
}

func TestOneofInputQueryArguments(t *testing.T) {
	literals := map[string]string{
		"text":   `{ text: "hello" }`,
		"status": `{ status: OPEN }`,
		"detail": `{ detail: { note: "note" } }`,
	}
	for member, literal := range literals {
		t.Run("literal "+member, func(t *testing.T) {
			svc := &testService{}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, `{ pickItem(pick: `+literal+`) { id } }`, nil, nil)
			assertNoErrors(t, resp)
			if len(svc.pickRequests) != 1 {
				t.Fatalf("pick requests = %d, want 1", len(svc.pickRequests))
			}
			assertPickRequest(t, svc.pickRequests[0], member)
		})
	}
	variables := map[string]map[string]any{
		"text":   {"text": "hello"},
		"status": {"status": "OPEN"},
		"detail": {"detail": map[string]any{"note": "note"}},
	}
	for member, value := range variables {
		t.Run("variable "+member, func(t *testing.T) {
			svc := &testService{}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, `query Q($pick: PickItemRequestPickInput!) {
				pickItem(pick: $pick) { id }
			}`, map[string]any{"pick": value}, nil)
			assertNoErrors(t, resp)
			if len(svc.pickRequests) != 1 {
				t.Fatalf("pick requests = %d, want 1", len(svc.pickRequests))
			}
			assertPickRequest(t, svc.pickRequests[0], member)
		})
	}
}

func TestOneofInputMutationInput(t *testing.T) {
	literals := map[string]string{
		"text":   `{ text: "hello" }`,
		"status": `{ status: OPEN }`,
		"detail": `{ detail: { note: "note" } }`,
	}
	for member, literal := range literals {
		t.Run("literal "+member, func(t *testing.T) {
			svc := &testService{}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, `mutation { pickItem(input: { pick: `+literal+` }) { item { id } } }`, nil, nil)
			assertNoErrors(t, resp)
			if len(svc.pickMutationRequests) != 1 {
				t.Fatalf("pick mutation requests = %d, want 1", len(svc.pickMutationRequests))
			}
			assertPickRequest(t, svc.pickMutationRequests[0], member)
		})
	}
	variables := map[string]map[string]any{
		"text":   {"text": "hello"},
		"status": {"status": "OPEN"},
		"detail": {"detail": map[string]any{"note": "note"}},
	}
	for member, value := range variables {
		t.Run("variable "+member, func(t *testing.T) {
			svc := &testService{}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, `mutation M($input: PickItemRequestInput!) {
				pickItem(input: $input) { item { id } }
			}`, map[string]any{"input": map[string]any{"pick": value}}, nil)
			assertNoErrors(t, resp)
			if len(svc.pickMutationRequests) != 1 {
				t.Fatalf("pick mutation requests = %d, want 1", len(svc.pickMutationRequests))
			}
			assertPickRequest(t, svc.pickMutationRequests[0], member)
		})
	}
}

func TestOneofInputVariableErrors(t *testing.T) {
	cases := []struct {
		name  string
		query string
		vars  map[string]any
	}{
		{
			name:  "argument two keys",
			query: `query Q($pick: PickItemRequestPickInput!) { pickItem(pick: $pick) { id } }`,
			vars:  map[string]any{"pick": map[string]any{"text": "hello", "status": "OPEN"}},
		},
		{
			name:  "argument zero keys",
			query: `query Q($pick: PickItemRequestPickInput!) { pickItem(pick: $pick) { id } }`,
			vars:  map[string]any{"pick": map[string]any{}},
		},
		{
			name:  "argument null value",
			query: `query Q($pick: PickItemRequestPickInput!) { pickItem(pick: $pick) { id } }`,
			vars:  map[string]any{"pick": map[string]any{"text": nil}},
		},
		{
			name:  "input two keys",
			query: `mutation M($input: PickItemRequestInput!) { pickItem(input: $input) { item { id } } }`,
			vars:  map[string]any{"input": map[string]any{"pick": map[string]any{"text": "hello", "status": "OPEN"}}},
		},
		{
			name:  "input zero keys",
			query: `mutation M($input: PickItemRequestInput!) { pickItem(input: $input) { item { id } } }`,
			vars:  map[string]any{"input": map[string]any{"pick": map[string]any{}}},
		},
		{
			name:  "input null value",
			query: `mutation M($input: PickItemRequestInput!) { pickItem(input: $input) { item { id } } }`,
			vars:  map[string]any{"input": map[string]any{"pick": map[string]any{"text": nil}}},
		},
		{
			name:  "squash field two keys",
			query: `mutation M($input: CreateItemRequestInput!) { createItem(input: $input) { item { id } } }`,
			vars: map[string]any{"input": map[string]any{
				"id":      "x",
				"content": map[string]any{"money": map[string]any{"currency": "USD"}, "detail": map[string]any{"note": "n"}},
			}},
		},
		{
			name:  "squash field zero keys",
			query: `mutation M($input: CreateItemRequestInput!) { createItem(input: $input) { item { id } } }`,
			vars:  map[string]any{"input": map[string]any{"id": "x", "content": map[string]any{}}},
		},
		{
			name:  "squash field null value",
			query: `mutation M($input: CreateItemRequestInput!) { createItem(input: $input) { item { id } } }`,
			vars:  map[string]any{"input": map[string]any{"id": "x", "content": map[string]any{"detail": nil}}},
		},
		{
			name:  "squash list field two keys",
			query: `mutation M($input: CreateItemRequestInput!) { createItem(input: $input) { item { id } } }`,
			vars: map[string]any{"input": map[string]any{
				"id": "x",
				"contents": []any{map[string]any{
					"money":  map[string]any{"currency": "USD", "units": 1, "nanos": "0"},
					"detail": map[string]any{"note": "n"},
				}},
			}},
		},
		{
			name:  "nullable variable in oneof literal",
			query: `query Q($x: String) { pickItem(pick: { text: $x }) { id } }`,
			vars:  map[string]any{"x": "hello"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &testService{}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, tc.query, tc.vars, nil)
			if resp.Status != 200 {
				t.Fatalf("status = %d", resp.Status)
			}
			if resp.HasData {
				t.Fatalf("invalid variable response must omit data: %s", resp.Body)
			}
			if len(resp.Errors) == 0 {
				t.Fatalf("expected errors; body=%s", resp.Body)
			}
			if len(svc.pickRequests) != 0 || len(svc.pickMutationRequests) != 0 || len(svc.createRequests) != 0 {
				t.Fatalf("RPC was called despite invalid variable")
			}
		})
	}
}

func TestOneofInputLiteralErrors(t *testing.T) {
	cases := []struct {
		name  string
		query string
	}{
		{
			name:  "argument two keys",
			query: `{ pickItem(pick: { text: "hello", status: OPEN }) { id } }`,
		},
		{
			name:  "argument zero keys",
			query: `{ pickItem(pick: {}) { id } }`,
		},
		{
			name:  "argument null value",
			query: `{ pickItem(pick: { text: null }) { id } }`,
		},
		{
			name:  "input two keys",
			query: `mutation { pickItem(input: { pick: { text: "hello", status: OPEN } }) { item { id } } }`,
		},
		{
			name:  "input zero keys",
			query: `mutation { pickItem(input: { pick: {} }) { item { id } } }`,
		},
		{
			name:  "input null value",
			query: `mutation { pickItem(input: { pick: { text: null } }) { item { id } } }`,
		},
		{
			name:  "squash field two keys",
			query: `mutation { createItem(input: { id: "x", content: { money: { currency: "USD" }, detail: { note: "n" } } }) { item { id } } }`,
		},
		{
			name:  "squash field zero keys",
			query: `mutation { createItem(input: { id: "x", content: {} }) { item { id } } }`,
		},
		{
			name:  "squash field null value",
			query: `mutation { createItem(input: { id: "x", content: { detail: null } }) { item { id } } }`,
		},
		{
			name:  "squash list field two keys",
			query: `mutation { createItem(input: { id: "x", contents: [{ money: { currency: "USD", units: 1, nanos: "0" }, detail: { note: "n" } }] }) { item { id } } }`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &testService{}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, tc.query, nil, nil)
			if resp.HasData || len(resp.Errors) == 0 {
				t.Fatalf("response = %s, want validation errors without data", resp.Body)
			}
			if len(svc.pickRequests) != 0 || len(svc.pickMutationRequests) != 0 || len(svc.createRequests) != 0 {
				t.Fatalf("RPC was called despite invalid literal")
			}
		})
	}
}

func TestInputOneofOmittedLeavesUnset(t *testing.T) {
	svc := &testService{}
	h := buildHandler(t, svc, nil, nil)
	resp := doGraphQL(t, h, `{
		previewItem(id: "a") { item { id } }
		previewItemNull: previewItem(id: "b", contact: null) { item { id } }
	}`, nil, nil)
	assertNoErrors(t, resp)
	if len(svc.previewRequests) != 2 {
		t.Fatalf("preview requests = %d, want 2", len(svc.previewRequests))
	}
	for _, req := range svc.previewRequests {
		if req.GetContact() != nil {
			t.Fatalf("contact is set: %+v", req)
		}
	}

	svc = &testService{}
	h = buildHandler(t, svc, nil, nil)
	resp = doGraphQL(t, h, `mutation {
		a: createItem(input: { id: "a" }) { item { id } }
		b: createItem(input: { id: "b", contact: null }) { item { id } }
	}`, nil, nil)
	assertNoErrors(t, resp)
	if len(svc.createRequests) != 2 {
		t.Fatalf("create requests = %d, want 2", len(svc.createRequests))
	}
	for _, req := range svc.createRequests {
		if req.GetContact() != nil || req.GetContent() != nil || len(req.GetContents()) != 0 {
			t.Fatalf("oneof fields are set: %+v", req)
		}
	}
}

func TestInputOneofRequiredOmitted(t *testing.T) {
	cases := []struct {
		name  string
		query string
	}{
		{name: "query argument missing", query: `{ pickItem { id } }`},
		{name: "query argument null", query: `{ pickItem(pick: null) { id } }`},
		{name: "mutation input missing", query: `mutation { pickItem(input: {}) { item { id } } }`},
		{name: "mutation input null", query: `mutation { pickItem(input: { pick: null }) { item { id } } }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &testService{}
			h := buildHandler(t, svc, nil, nil)
			resp := doGraphQL(t, h, tc.query, nil, nil)
			if resp.HasData || len(resp.Errors) == 0 {
				t.Fatalf("response = %s, want validation errors without data", resp.Body)
			}
			if len(svc.pickRequests) != 0 || len(svc.pickMutationRequests) != 0 {
				t.Fatalf("RPC was called despite missing required oneof")
			}
		})
	}
}

func TestSquashUnionInputFields(t *testing.T) {
	assertContent := func(t *testing.T, c *itemsv1.Content) {
		t.Helper()
		if c == nil {
			t.Fatalf("content is nil")
		}
	}
	t.Run("mutation literal", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation {
			createItem(input: {
				id: "x"
				content: { money: { currency: "USD", units: 5, nanos: "0" } }
				contents: [{ detail: { note: "a" } }, { money: { currency: "JPY", units: 1, nanos: "0" } }]
			}) { item { id } }
		}`, nil, nil)
		assertNoErrors(t, resp)
		req := svc.createRequests[0]
		assertContent(t, req.GetContent())
		if req.GetContent().GetMoney().GetCurrency() != "USD" || req.GetContent().GetMoney().GetUnits() != 5 || req.GetContent().GetDetail() != nil {
			t.Fatalf("content = %+v", req.GetContent())
		}
		if len(req.GetContents()) != 2 {
			t.Fatalf("contents = %+v", req.GetContents())
		}
		if req.GetContents()[0].GetDetail().GetNote() != "a" || req.GetContents()[0].GetMoney() != nil {
			t.Fatalf("contents[0] = %+v", req.GetContents()[0])
		}
		if req.GetContents()[1].GetMoney().GetCurrency() != "JPY" || req.GetContents()[1].GetDetail() != nil {
			t.Fatalf("contents[1] = %+v", req.GetContents()[1])
		}
	})
	t.Run("mutation variable", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($input: CreateItemRequestInput!) {
			createItem(input: $input) { item { id } }
		}`, map[string]any{"input": map[string]any{
			"id":      "x",
			"content": map[string]any{"detail": map[string]any{"note": "v"}},
			"contents": []any{
				map[string]any{"money": map[string]any{"currency": "EUR", "units": 2, "nanos": "0"}},
				map[string]any{"detail": map[string]any{"note": "w"}},
			},
		}}, nil)
		assertNoErrors(t, resp)
		req := svc.createRequests[0]
		if req.GetContent().GetDetail().GetNote() != "v" || req.GetContent().GetMoney() != nil {
			t.Fatalf("content = %+v", req.GetContent())
		}
		if len(req.GetContents()) != 2 {
			t.Fatalf("contents = %+v", req.GetContents())
		}
		if req.GetContents()[0].GetMoney().GetCurrency() != "EUR" || req.GetContents()[1].GetDetail().GetNote() != "w" {
			t.Fatalf("contents = %+v", req.GetContents())
		}
	})
	t.Run("query literal", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ previewItem(
			id: "x"
			content: { detail: { note: "q" } }
			contents: [{ money: { currency: "USD", units: 1, nanos: "0" } }]
		) { item { id } } }`, nil, nil)
		assertNoErrors(t, resp)
		req := svc.previewRequests[0]
		if req.GetContent().GetDetail().GetNote() != "q" || req.GetContent().GetMoney() != nil {
			t.Fatalf("content = %+v", req.GetContent())
		}
		if len(req.GetContents()) != 1 || req.GetContents()[0].GetMoney().GetCurrency() != "USD" {
			t.Fatalf("contents = %+v", req.GetContents())
		}
	})
	t.Run("query variable", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `query Q($content: ContentInput, $contents: [ContentInput!]) {
			previewItem(id: "x", content: $content, contents: $contents) { item { id } }
		}`, map[string]any{
			"content":  map[string]any{"money": map[string]any{"currency": "USD", "units": 9, "nanos": "0"}},
			"contents": []any{map[string]any{"detail": map[string]any{"note": "z"}}},
		}, nil)
		assertNoErrors(t, resp)
		req := svc.previewRequests[0]
		if req.GetContent().GetMoney().GetCurrency() != "USD" || req.GetContent().GetMoney().GetUnits() != 9 || req.GetContent().GetDetail() != nil {
			t.Fatalf("content = %+v", req.GetContent())
		}
		if len(req.GetContents()) != 1 || req.GetContents()[0].GetDetail().GetNote() != "z" {
			t.Fatalf("contents = %+v", req.GetContents())
		}
	})
}

func TestSquashRequestRPCFields(t *testing.T) {
	t.Run("query literal", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `{ previewSquash(choice: { text: "hello" }) { id } }`, nil, nil)
		assertNoErrors(t, resp)
		if len(svc.previewSquashRequests) != 1 || svc.previewSquashRequests[0].GetText() != "hello" || svc.previewSquashRequests[0].GetStatus() != itemsv1.Status_STATUS_UNSPECIFIED {
			t.Fatalf("PreviewSquash requests = %+v", svc.previewSquashRequests)
		}
	})
	t.Run("query variable", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `query Q($choice: SquashRequestInput) {
			previewSquash(choice: $choice) { id }
		}`, map[string]any{"choice": map[string]any{"status": "OPEN"}}, nil)
		assertNoErrors(t, resp)
		if len(svc.previewSquashRequests) != 1 || svc.previewSquashRequests[0].GetStatus() != itemsv1.Status_STATUS_OPEN || svc.previewSquashRequests[0].GetText() != "" {
			t.Fatalf("PreviewSquash requests = %+v", svc.previewSquashRequests)
		}
	})
	t.Run("mutation literal", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation { createSquash(input: { text: "hello" }) { item { id } } }`, nil, nil)
		assertNoErrors(t, resp)
		if len(svc.createSquashRequests) != 1 || svc.createSquashRequests[0].GetText() != "hello" || svc.createSquashRequests[0].GetStatus() != itemsv1.Status_STATUS_UNSPECIFIED {
			t.Fatalf("CreateSquash requests = %+v", svc.createSquashRequests)
		}
	})
	t.Run("mutation variable", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($input: SquashRequestInput!) {
			createSquash(input: $input) { item { id } }
		}`, map[string]any{"input": map[string]any{"status": "OPEN"}}, nil)
		assertNoErrors(t, resp)
		if len(svc.createSquashRequests) != 1 || svc.createSquashRequests[0].GetStatus() != itemsv1.Status_STATUS_OPEN || svc.createSquashRequests[0].GetText() != "" {
			t.Fatalf("CreateSquash requests = %+v", svc.createSquashRequests)
		}
	})
}

func TestOneofMemberSquashUnion(t *testing.T) {
	t.Run("literal", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation {
			createItem(input: {
				id: "x"
				contentChoice: { pick: { content: { money: { currency: "USD", units: 1, nanos: "0" } } } }
			}) { item { id } }
		}`, nil, nil)
		assertNoErrors(t, resp)
		choice := svc.createRequests[0].GetContentChoice()
		if choice.GetContent().GetMoney().GetCurrency() != "USD" || choice.GetText() != "" {
			t.Fatalf("content choice = %+v", choice)
		}
	})
	t.Run("variable", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `mutation M($input: CreateItemRequestInput!) {
			createItem(input: $input) { item { id } }
		}`, map[string]any{"input": map[string]any{
			"id": "x",
			"contentChoice": map[string]any{
				"pick": map[string]any{"content": map[string]any{"detail": map[string]any{"note": "n"}}},
			},
		}}, nil)
		assertNoErrors(t, resp)
		choice := svc.createRequests[0].GetContentChoice()
		if choice.GetContent().GetDetail().GetNote() != "n" || choice.GetText() != "" {
			t.Fatalf("content choice = %+v", choice)
		}
	})
}

func TestOneofInputVariableDefaultValue(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `query Q($pick: PickItemRequestPickInput! = { text: "hello" }) {
			pickItem(pick: $pick) { id }
		}`, nil, nil)
		assertNoErrors(t, resp)
		if len(svc.pickRequests) != 1 || svc.pickRequests[0].GetText() != "hello" {
			t.Fatalf("pick requests = %+v", svc.pickRequests)
		}
	})
	t.Run("invalid two keys", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `query Q($pick: PickItemRequestPickInput! = { text: "hello", status: OPEN }) {
			pickItem(pick: $pick) { id }
		}`, nil, nil)
		if resp.HasData || len(resp.Errors) == 0 {
			t.Fatalf("response = %s, want validation errors without data", resp.Body)
		}
		if len(svc.pickRequests) != 0 {
			t.Fatalf("RPC was called despite invalid variable default")
		}
	})
	t.Run("invalid null value", func(t *testing.T) {
		svc := &testService{}
		h := buildHandler(t, svc, nil, nil)
		resp := doGraphQL(t, h, `query Q($pick: PickItemRequestPickInput! = { text: null }) {
			pickItem(pick: $pick) { id }
		}`, nil, nil)
		if resp.HasData || len(resp.Errors) == 0 {
			t.Fatalf("response = %s, want validation errors without data", resp.Body)
		}
		if len(svc.pickRequests) != 0 {
			t.Fatalf("RPC was called despite invalid variable default")
		}
	})
}
