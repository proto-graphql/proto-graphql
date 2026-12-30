package graphqlconnect

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

// NewHandler builds the GraphQL handler of one subgraph.
//
// The handler executes GraphQL operations by calling the RPCs through server,
// so the server's interceptors and RPC implementations run as they do for
// Connect requests. Response headers and trailers written by an RPC handler
// are not copied to the GraphQL response, because one GraphQL request may call
// several RPCs.
//
// In addition to Query, Mutation, and proto field resolution, the handler
// executes federation lookups: declared lookup fields resolve entities through
// their RPC, _entities resolves entities of this service through their lookup
// RPC and returns key-only values for types from other subgraphs, and reference
// fields resolve entities through the target entity's resolver or as key-only
// values; batch RPC fields and BatchGet-form lookups group selections at the
// same field position, including across nested lists and aliases, into one
// call, while non-batch RPC fields call once per parent. All such calls go
// through server.Call with the same interceptors and error handling as root
// fields.
//
// The handler does not limit the size of the HTTP request body; wrap it with
// http.MaxBytesHandler when a limit is needed.
func NewHandler(server *connect.Server, sg *Subgraph, opts ...Option) (http.Handler, error) {
	return newHandler(server, sg, opts...)
}

// Mount builds the handler with NewHandler and registers it on mux under pattern.
// It returns an error when pattern is empty or NewHandler fails.
func Mount(mux ServeMux, pattern string, server *connect.Server, sg *Subgraph, opts ...Option) error {
	if pattern == "" {
		return errors.New("graphqlconnect: mount pattern is empty")
	}
	h, err := NewHandler(server, sg, opts...)
	if err != nil {
		return err
	}
	mux.Handle(pattern, h)
	return nil
}

type handler struct {
	c *compiled
}

func newHandler(server *connect.Server, sg *Subgraph, opts ...Option) (http.Handler, error) {
	c, err := newCompiled(server, sg, opts...)
	if err != nil {
		return nil, err
	}
	return &handler{c: c}, nil
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeErrorStatus(w, http.StatusMethodNotAllowed, fmt.Sprintf("HTTP method %s is not allowed", r.Method))
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		writeErrorStatus(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return
	}
	req, err := parseGraphQLRequest(r.Body)
	if err != nil {
		writeErrorStatus(w, http.StatusBadRequest, err.Error())
		return
	}
	doc, gqlErrs := h.c.loadQuery(req.query)
	if len(gqlErrs) > 0 {
		errs := make([]*graphQLError, 0, len(gqlErrs))
		for _, e := range gqlErrs {
			errs = append(errs, &graphQLError{Message: gqlErrorMessage(e)})
		}
		writeJSONResponse(w, http.StatusOK, errorResponse{Errors: errs})
		return
	}
	op, err := selectOperation(doc, req.operationName, req.hasOperationName)
	if err != nil {
		writeJSONResponse(w, http.StatusOK, errorResponse{Errors: []*graphQLError{{Message: err.Error()}}})
		return
	}
	vars, err := coerceVariables(h.c.schema, op, req.variables)
	if err != nil {
		writeJSONResponse(w, http.StatusOK, errorResponse{Errors: []*graphQLError{{Message: err.Error()}}})
		return
	}
	ex := &executor{c: h.c, doc: doc, vars: vars, httpReq: r}
	data, execErrs := ex.execute(op)
	writeJSONResponse(w, http.StatusOK, executionResponse{data: data, errors: execErrs})
}

type graphQLRequest struct {
	query            string
	variables        map[string]any
	operationName    string
	hasOperationName bool
}

func parseGraphQLRequest(body io.Reader) (*graphQLRequest, error) {
	dec := json.NewDecoder(body)
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("invalid JSON body: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("invalid JSON body: unexpected trailing data")
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("request body must be a JSON object")
	}
	qRaw, ok := obj["query"]
	if !ok {
		return nil, errors.New("query is required")
	}
	q, ok := qRaw.(string)
	if !ok {
		return nil, errors.New("query must be a string")
	}
	req := &graphQLRequest{query: q, variables: map[string]any{}}
	if vRaw, ok := obj["variables"]; ok && vRaw != nil {
		variables, ok := vRaw.(map[string]any)
		if !ok {
			return nil, errors.New("variables must be an object or null")
		}
		req.variables = variables
	}
	if oRaw, ok := obj["operationName"]; ok && oRaw != nil {
		name, ok := oRaw.(string)
		if !ok {
			return nil, errors.New("operationName must be a string or null")
		}
		req.operationName = name
		req.hasOperationName = true
	}
	return req, nil
}

func selectOperation(doc *ast.QueryDocument, name string, hasName bool) (*ast.OperationDefinition, error) {
	if hasName {
		op := doc.Operations.ForName(name)
		if op == nil {
			return nil, fmt.Errorf("operation %q is not defined", name)
		}
		return op, nil
	}
	if len(doc.Operations) == 0 {
		return nil, errors.New("query contains no operation")
	}
	if len(doc.Operations) > 1 {
		return nil, errors.New("operationName is required when the query contains multiple operations")
	}
	return doc.Operations[0], nil
}

func gqlErrorMessage(err error) string {
	var gqlErr *gqlerror.Error
	if errors.As(err, &gqlErr) && gqlErr != nil && gqlErr.Message != "" {
		return gqlErr.Message
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

func writeErrorStatus(w http.ResponseWriter, status int, message string) {
	writeJSONResponse(w, status, errorResponse{Errors: []*graphQLError{{Message: message}}})
}

func writeJSONResponse(w http.ResponseWriter, status int, payload any) {
	if resp, ok := payload.(executionResponse); ok {
		buf := acquireResponseJSONBuffer()
		b, err := appendExecutionResponse((*buf)[:0], resp)
		if err != nil {
			releaseResponseJSONBuffer(buf, b)
			writeEncodeFailure(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(b)
		releaseResponseJSONBuffer(buf, b)
		return
	}
	if resp, ok := payload.(errorResponse); ok {
		buf := acquireResponseJSONBuffer()
		b, err := appendErrorResponse((*buf)[:0], resp)
		if err != nil {
			releaseResponseJSONBuffer(buf, b)
			writeEncodeFailure(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(b)
		releaseResponseJSONBuffer(buf, b)
		return
	}
	b, err := json.Marshal(payload)
	if err != nil {
		writeEncodeFailure(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func writeEncodeFailure(w http.ResponseWriter, err error) {
	fallback, _ := appendErrorResponse(nil, errorResponse{Errors: []*graphQLError{{Message: "failed to encode response: " + err.Error()}}})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write(fallback)
}
