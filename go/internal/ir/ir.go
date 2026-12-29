// Package ir defines the intermediate representation of a subgraph that the
// generator embeds in Go code and the runtime interprets at startup.
package ir

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Version is the IR format version. The runtime rejects any other value.
const Version = 3

// Federation dialects select the subgraph protocol the IR describes.
const (
	// FederationGraphQL is the experimental GraphQL Federation specification
	// dialect. The specification is a draft, so the output and behavior can
	// change as the specification evolves.
	FederationGraphQL = "graphql"
	// FederationApollo2 is the Apollo Federation 2 subgraph protocol dialect.
	FederationApollo2 = "apollo2"
)

// ValidFederation reports whether s names a supported federation dialect.
func ValidFederation(s string) bool {
	return s == FederationGraphQL || s == FederationApollo2
}

type Subgraph struct {
	Version    int       `json:"version"`
	Service    string    `json:"service"`            // proto full name of the service
	Federation string    `json:"federation"`         // "graphql" or "apollo2"
	Query      []*Field  `json:"query,omitempty"`    // fields of Query
	Mutation   []*Field  `json:"mutation,omitempty"` // fields of Mutation
	Objects    []*Object `json:"objects,omitempty"`
	Inputs     []*Input  `json:"inputs,omitempty"`
	Enums      []*Enum   `json:"enums,omitempty"`
	Unions     []*Union  `json:"unions,omitempty"`
	Scalars    []string  `json:"scalars,omitempty"` // custom scalars in use
}

type Object struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Message     string   `json:"message,omitempty"` // proto full name; empty for a type defined by another subgraph
	Fields      []*Field `json:"fields,omitempty"`
	Key         []string `json:"key,omitempty"` // GraphQL field names of the entity key; empty if not an entity
	// Lookup is the GraphQL name of the Query field that looks up this entity.
	// In the graphql dialect it is set for every lookup, including internal and
	// automatic lookups. In the apollo2 dialect it is empty for internal and
	// automatic lookups, which are not Query fields and resolve through
	// _entities. It is empty when this service has no lookup field for the
	// entity.
	Lookup    string `json:"lookup,omitempty"`
	Shareable bool   `json:"shareable,omitempty"`
	// Resolvable marks a keyed type that _entities resolves in the apollo2
	// dialect. It is set for entities of this service and for types from
	// another subgraph extended with fields; reference-only types leave it
	// unset and are printed with `resolvable: false`.
	Resolvable bool `json:"resolvable,omitempty"`
	// EntityResolver describes how _entities resolves an entity of this
	// service from a representation key in the apollo2 dialect. It is nil for
	// types defined by another subgraph.
	EntityResolver *EntityResolver `json:"entityResolver,omitempty"`
}

type Field struct {
	Name              string      `json:"name"`
	Description       string      `json:"description,omitempty"`
	DeprecationReason string      `json:"deprecationReason,omitempty"`
	Type              TypeRef     `json:"type"`
	Args              []*Argument `json:"args,omitempty"`
	// Lookup marks a Query field that looks up the entity it returns. The
	// graphql dialect prints `@lookup`; the apollo2 dialect prints an ordinary
	// Query field and resolves the entity through Object.EntityResolver.
	Lookup bool `json:"lookup,omitempty"`
	// Internal marks a lookup field that is hidden from the composite schema.
	// The graphql dialect prints `@internal`; the apollo2 dialect omits the
	// field from Query and resolves the entity only through _entities.
	Internal bool        `json:"internal,omitempty"`
	Source   FieldSource `json:"source"`
}

type TypeKind string

const (
	KindScalar TypeKind = "scalar"
	KindEnum   TypeKind = "enum"
	KindObject TypeKind = "object"
	KindUnion  TypeKind = "union"
	KindInput  TypeKind = "input"
)

// TypeRef names a GraphQL type. List items are always non-null.
type TypeRef struct {
	Name     string   `json:"name"`
	Kind     TypeKind `json:"kind"`
	List     bool     `json:"list,omitempty"`
	Nullable bool     `json:"nullable,omitempty"` // nullability of the field itself (of the list, when List)
}

// FieldSource says where a field's value comes from. Exactly one member is set.
type FieldSource struct {
	ProtoField *ProtoFieldSource `json:"protoField,omitempty"`
	Oneof      *OneofSource      `json:"oneof,omitempty"`
	Reference  *ReferenceSource  `json:"reference,omitempty"`
	RPC        *RPCSource        `json:"rpc,omitempty"`
	Key        *KeySource        `json:"key,omitempty"`
	KeyObject  *KeyObjectSource  `json:"keyObject,omitempty"`
	Noop       *NoopSource       `json:"noop,omitempty"`
}

// KeySource reads the key field of a type defined by another subgraph from the
// key held by the parent value: the lookup argument or the key carried by a
// reference. Message and Number name the proto field that transports the key
// between this service and that type, so the runtime can apply the scalar
// codec to the key value.
type KeySource struct {
	Message string `json:"message,omitempty"` // proto full name of the message carrying the key
	Number  int32  `json:"number,omitempty"`  // proto field number carrying the key
}

// KeyObjectSource builds an object value from the lookup argument named Key
// without calling an RPC. It backs the automatic internal lookup of an entity
// defined by another subgraph.
type KeyObjectSource struct {
	Key string `json:"key"` // GraphQL field name of the entity key, also the argument name
}

// NoopSource always resolves to true. It backs the `_` field that keeps a
// type with no other fields valid.
type NoopSource struct{}

type ProtoFieldSource struct {
	Number int32 `json:"number"` // proto field number on the object's message
}

type OneofSource struct {
	Name string `json:"name"` // proto oneof name on the object's message
}

// ReferenceSource exposes an ID-holding proto field as a reference to an entity.
type ReferenceSource struct {
	Number int32  `json:"number"` // proto field number holding the key value
	Key    string `json:"key"`    // GraphQL field name of the referenced entity's key
}

type RPCSource struct {
	Procedure     string     `json:"procedure"`          // "/pkg.Service/Method"
	InputArg      bool       `json:"inputArg,omitempty"` // the whole request is a single `input` argument
	Bindings      []*Binding `json:"bindings,omitempty"`
	ResponseField int32      `json:"responseField,omitempty"` // proto field number on the response; 0 = the whole response
	ReturnsTrue   bool       `json:"returnsTrue,omitempty"`   // the response is google.protobuf.Empty; the field is Boolean and always true
	// Batch is set when a batch RPC backs a field on an object type. When
	// Batch is set, ResponseField is 0.
	Batch *Batch `json:"batch,omitempty"`
}

type Binding struct {
	RequestField int32  `json:"requestField"` // proto field number on the request
	ParentField  string `json:"parentField"`  // GraphQL field name on the parent type
}

// EntityResolver describes the RPC that resolves an entity of this service in
// the apollo2 dialect. Either Batch is set for a BatchGet-form lookup, or
// KeyField and ResponseField describe a Get-form lookup.
type EntityResolver struct {
	Procedure string `json:"procedure"` // "/pkg.Service/Method"
	// KeyField is the proto field number on the request that receives the key
	// for a Get-form lookup. It is unused when Batch is set.
	KeyField int32 `json:"keyField,omitempty"`
	// ResponseField is the proto field number carrying the entity on the
	// response for a Get-form lookup; 0 means the whole response is the
	// entity. It is unused when Batch is set.
	ResponseField int32 `json:"responseField,omitempty"`
	// Batch is set for a BatchGet-form lookup.
	Batch *Batch `json:"batch,omitempty"`
}

type Batch struct {
	KeyField     int32  `json:"keyField"`    // proto field number of the key list on the request
	EntityField  int32  `json:"entityField"` // proto field number of the entity list on the response
	EntityKey    int32  `json:"entityKey"`   // proto field number of the key on the entity message
	Group        bool   `json:"group,omitempty"`
	MaxBatchSize uint32 `json:"maxBatchSize,omitempty"`
}

type Argument struct {
	Name              string  `json:"name"`
	Description       string  `json:"description,omitempty"`
	DeprecationReason string  `json:"deprecationReason,omitempty"`
	Type              TypeRef `json:"type"`
	RequestField      int32   `json:"requestField,omitempty"` // proto field number on the request; 0 for the `input`, oneof, and batch lookup key arguments
	Oneof             string  `json:"oneof,omitempty"`        // proto oneof name on the request when the argument selects a oneof member
}

type Input struct {
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Message     string        `json:"message"`         // proto full name
	OneOf       bool          `json:"oneOf,omitempty"` // the type is a OneOf Input Object
	Oneof       string        `json:"oneof,omitempty"` // proto oneof name the OneOf Input Object selects a member of
	Fields      []*InputField `json:"fields,omitempty"`
}

type InputField struct {
	Name              string  `json:"name"`
	Description       string  `json:"description,omitempty"`
	DeprecationReason string  `json:"deprecationReason,omitempty"`
	Type              TypeRef `json:"type"`
	Number            int32   `json:"number"`          // proto field number; 0 for the noop `_` field and oneof fields
	Oneof             string  `json:"oneof,omitempty"` // proto oneof name on the input's message when the field selects a oneof member
}

type Enum struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Enum        string `json:"enum"` // proto full name
	// Values holds only the values exposed in GraphQL. Values whose numbers
	// appear in Unspecified or Ignored are not included.
	Values      []*EnumValue `json:"values,omitempty"`
	Unspecified *int32       `json:"unspecified,omitempty"` // number of the `_UNSPECIFIED` value hidden from GraphQL
	Ignored     []int32      `json:"ignored,omitempty"`     // numbers of values hidden by the ignore option
}

type EnumValue struct {
	Name              string `json:"name"`
	Number            int32  `json:"number"`
	Description       string `json:"description,omitempty"`
	DeprecationReason string `json:"deprecationReason,omitempty"`
}

type Union struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Message     string         `json:"message"` // proto full name of the message that owns the oneof
	Oneof       string         `json:"oneof"`   // proto oneof name
	Members     []*UnionMember `json:"members,omitempty"`
}

type UnionMember struct {
	Type   string `json:"type"`   // GraphQL object type name
	Number int32  `json:"number"` // proto field number of the oneof member
}

// Encode serializes s as indented JSON. Keys appear in struct field order.
func Encode(s *Subgraph) (string, error) {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Decode parses IR JSON. Unknown keys and any version other than Version are
// rejected. The version is checked before unknown keys are rejected, so JSON
// with another version reports a version error even when it contains fields
// this version does not know.
func Decode(data string) (*Subgraph, error) {
	var header struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal([]byte(data), &header); err != nil {
		return nil, fmt.Errorf("decode subgraph IR: %w", err)
	}
	if header.Version != Version {
		return nil, fmt.Errorf("unsupported IR version %d (want %d)", header.Version, Version)
	}
	dec := json.NewDecoder(strings.NewReader(data))
	dec.DisallowUnknownFields()
	var s Subgraph
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("decode subgraph IR: %w", err)
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			err = errors.New("unexpected trailing JSON value")
		}
		return nil, fmt.Errorf("decode subgraph IR: %w", err)
	}
	return &s, nil
}
