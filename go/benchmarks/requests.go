package benchmarks

import (
	"encoding/json"
	"fmt"
)

func jsonBody(query string, variables map[string]any) []byte {
	payload := map[string]any{"query": query}
	if variables != nil {
		payload["variables"] = variables
	}
	b, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return b
}

const entitiesReviewQuery = `query($representations: [_Any!]!) {
  _entities(representations: $representations) {
    ... on Review { id body }
  }
}`

const entitiesUserQuery = `query($representations: [_Any!]!) {
  _entities(representations: $representations) {
    ... on User { id reviews { id body } }
  }
}`

func singleObjectBody() []byte {
	return jsonBody(`{ review(id: "r1") { id body } }`, nil)
}

func listBody(n int) []byte {
	return jsonBody(fmt.Sprintf(`{ reviewsByUser(userId: "u1", pageSize: %d) { id body author { id } } }`, n), nil)
}

func entitiesReviewBody(n int) []byte {
	reps := make([]map[string]any, n)
	for i := range reps {
		reps[i] = map[string]any{"__typename": "Review", "id": fmt.Sprintf("r%d", i)}
	}
	return jsonBody(entitiesReviewQuery, map[string]any{"representations": reps})
}

func entitiesUserBody(n int) []byte {
	reps := make([]map[string]any, n)
	for i := range reps {
		reps[i] = map[string]any{"__typename": "User", "id": fmt.Sprintf("u%d", i)}
	}
	return jsonBody(entitiesUserQuery, map[string]any{"representations": reps})
}

func mutationBody() []byte {
	return jsonBody(`mutation { createReview(input: { body: "New review", authorId: "u1" }) { review { id body } } }`, nil)
}

func variablesBody() []byte {
	return jsonBody(`query($id: ID!) { review(id: $id) { id body } }`, map[string]any{"id": "r1"})
}

func serviceSDLBody() []byte {
	return jsonBody(`{ _service { sdl } }`, nil)
}
