package graphqlconnect

type graphQLError struct {
	Message    string         `json:"message"`
	Path       []any          `json:"path,omitempty"`
	Extensions map[string]any `json:"extensions,omitempty"`
}

type orderedField struct {
	key   string
	value any
}

type orderedObject struct {
	fields []orderedField
}

type executionResponse struct {
	data   any
	errors []*graphQLError
}

type errorResponse struct {
	Errors []*graphQLError `json:"errors"`
}
