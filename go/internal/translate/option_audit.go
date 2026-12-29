package translate

// optionHandling is how the translator treats one field of graphql.schema.proto.
type optionHandling string

const (
	// optionHandlingUsed means translation reads the option to build the IR.
	optionHandlingUsed optionHandling = "used"
	// optionHandlingError means the translator rejects the option with a
	// generation error.
	optionHandlingError optionHandling = "error"
	// optionHandlingNoop means the option cannot change the translation result;
	// note explains why.
	optionHandlingNoop optionHandling = "noop"
)

// optionAuditEntry declares the handling of one field in one of the option
// messages defined in graphql/schema.proto.
type optionAuditEntry struct {
	message  string
	field    string
	handling optionHandling
	note     string
}

func (e optionAuditEntry) key() string {
	return e.message + "." + e.field
}

// optionAuditTable covers every field of the graphql.schema.proto option
// messages and their nested messages. Keeping it complete prevents a new
// option from being silently ignored when the proto is updated.
var optionAuditTable = []optionAuditEntry{
	// GraphqlSchemaOptions
	{message: "graphql.GraphqlSchemaOptions", field: "type_prefix", handling: optionHandlingUsed, note: "Prefixes generated GraphQL type names."},
	{message: "graphql.GraphqlSchemaOptions", field: "ignore_requests", handling: optionHandlingNoop, note: "Request messages are not suppressed by this option: fields of a declared RPC request still become arguments or input types, and only types reachable from the service declarations are emitted."},
	{message: "graphql.GraphqlSchemaOptions", field: "ignore_responses", handling: optionHandlingNoop, note: "Response messages are not suppressed by this option: fields of a declared RPC response still become output types or response fields, and only types reachable from the service declarations are emitted."},
	{message: "graphql.GraphqlSchemaOptions", field: "ignore", handling: optionHandlingUsed, note: "Omits the types declared in the proto file and fields whose message or enum type is in the file from output, input, and argument lists; fields named by response_field or batch.entity_field must be exposed as output and are rejected when ignored, while request wiring named by bindings.request_field or batch.key_field does not need to be exposed. A declared RPC request or response message in the file is rejected as a translation root."},
	{message: "graphql.GraphqlSchemaOptions", field: "requests_as_inputs", handling: optionHandlingError, note: "Rejected because renaming request messages to input types is not supported; checked on translated types and on declared RPC request and response messages. Remove the option or translate the request type explicitly."},
	{message: "graphql.GraphqlSchemaOptions", field: "responses_as_payloads", handling: optionHandlingError, note: "Rejected because renaming response messages to payload types is not supported; checked on translated types and on declared RPC request and response messages. Remove the option or translate the response type explicitly."},

	// GraphqlObjectTypeOptions
	{message: "graphql.GraphqlObjectTypeOptions", field: "ignore", handling: optionHandlingUsed, note: "Omits the message's GraphQL object and input types and fields whose type is the message from output, input, and argument lists; combining it with federation.key or federation.shareable is rejected regardless of how the message is reached, while a message in a file with (graphql.schema).ignore is outside the check. Fields named by response_field or batch.entity_field are rejected when ignored, request wiring named by bindings.request_field or batch.key_field is allowed, and a declared RPC request or response message that is ignored is rejected as a translation root."},
	{message: "graphql.GraphqlObjectTypeOptions", field: "squash_union", handling: optionHandlingUsed, note: "Emits a GraphQL union instead of an object type for the message in output types, and emits the message's input type as a OneOf Input Object when the message is used as an input type; the same squash conditions are checked on both sides."},
	{message: "graphql.GraphqlObjectTypeOptions", field: "interface", handling: optionHandlingError, note: "Rejected because GraphQL interfaces are not supported; checked on translated types and on declared RPC request and response messages. Use an object type or remove the option."},
	{message: "graphql.GraphqlObjectTypeOptions", field: "name", handling: optionHandlingUsed, note: "Overrides the generated GraphQL type name of the message."},
	{message: "graphql.GraphqlObjectTypeOptions", field: "federation", handling: optionHandlingUsed, note: "Reads the nested federation options (key and shareable) for the object type."},

	// GraphqlObjectTypeFederationOptions
	{message: "graphql.GraphqlObjectTypeFederationOptions", field: "key", handling: optionHandlingUsed, note: "Declares the field that identifies the message as a federation entity in output object types; an input-only message has no entity concept, so the option does not apply when the message is reached only as an input type."},
	{message: "graphql.GraphqlObjectTypeFederationOptions", field: "shareable", handling: optionHandlingUsed, note: "Marks the generated object type @shareable; rejected when the message is not translated as an object type (squash_union, interface, or mapped scalar) and when combined with (graphql.object_type).ignore regardless of how the message is reached. A file excluded by (graphql.schema).ignore is out of scope and its shareable is not checked; a message reached only as an input type has no object type and is not checked."},

	// GraphqlInputTypeOptions
	{message: "graphql.GraphqlInputTypeOptions", field: "no_partial", handling: optionHandlingNoop, note: "Partial input types are never generated, so suppressing them cannot change the output."},
	{message: "graphql.GraphqlInputTypeOptions", field: "ignore", handling: optionHandlingUsed, note: "Omits the message's GraphQL input type and fields whose message type is ignored as input from input types, arguments, and request messages (the same rule for all three); a scalar-mapped message is not dropped by this option. Request wiring named by bindings.request_field or batch.key_field does not need to be exposed and is allowed, while a declared RPC request message ignored by this option is rejected as a translation root."},

	// GraphqlFieldOptions
	{message: "graphql.GraphqlFieldOptions", field: "ignore", handling: optionHandlingUsed, note: "Omits the field from GraphQL output and input types and arguments; fields named by response_field or batch.entity_field must be exposed as output and are rejected when ignored, while request wiring named by bindings.request_field or batch.key_field does not need to be exposed."},
	{message: "graphql.GraphqlFieldOptions", field: "name", handling: optionHandlingUsed, note: "Overrides the GraphQL field or argument name; oneof member fields that become union members have no field name, so the option does not apply there, while it applies to fields of OneOf Input Objects."},
	{message: "graphql.GraphqlFieldOptions", field: "skip_resolver", handling: optionHandlingError, note: "Rejected when the field is translated into the output schema (object field, union member, response_field target, federation reference field, or batch.entity_field) because the Go implementation cannot call a resolver written by hand; one error is reported per field. Remove the option, and for response_field, entity key, and batch.entity_field fields ignore = true does not fix it; for regular object and union member fields, ignore = true omits the field."},
	{message: "graphql.GraphqlFieldOptions", field: "id", handling: optionHandlingUsed, note: "Maps the field to the GraphQL ID scalar in output and input types."},
	{message: "graphql.GraphqlFieldOptions", field: "output_nullability", handling: optionHandlingUsed, note: "Controls whether the field is non-null in GraphQL output types and reference fields; oneof member fields that become union members have no nullability, so the option does not apply there."},
	{message: "graphql.GraphqlFieldOptions", field: "input_nullability", handling: optionHandlingUsed, note: "Controls whether the field is non-null in GraphQL input types and lookup request fields; NON_NULL is rejected on members of OneOf Input Objects, whose fields are always nullable, while NULLABLE is accepted."},
	{message: "graphql.GraphqlFieldOptions", field: "partial_input_nullability", handling: optionHandlingNoop, note: "Partial input types are never generated, so partial input nullability cannot change the output."},
	{message: "graphql.GraphqlFieldOptions", field: "federation", handling: optionHandlingUsed, note: "Reads the nested federation options (reference) for the field."},

	// GraphqlFieldFederationOptions
	{message: "graphql.GraphqlFieldFederationOptions", field: "reference", handling: optionHandlingUsed, note: "Replaces the output field with a field that returns a referenced federation entity, resolved through the entity lookup field or as a key-only value for a type from another subgraph."},

	// GraphqlReferenceOptions
	{message: "graphql.GraphqlReferenceOptions", field: "type", handling: optionHandlingUsed, note: "Sets the GraphQL type of the referenced federation entity."},
	{message: "graphql.GraphqlReferenceOptions", field: "key", handling: optionHandlingUsed, note: "Sets the key field name on the referenced entity used to resolve it."},
	{message: "graphql.GraphqlReferenceOptions", field: "name", handling: optionHandlingUsed, note: "Sets the GraphQL field name that replaces the annotated field in the output type."},

	// GraphqlOneofOptions
	{message: "graphql.GraphqlOneofOptions", field: "ignore", handling: optionHandlingUsed, note: "Omits the oneof union from object types and omits the oneof field or argument, its OneOf Input Object, and its members from input types."},

	// GraphqlEnumOptions
	{message: "graphql.GraphqlEnumOptions", field: "ignore", handling: optionHandlingUsed, note: "Omits the enum type and fields whose enum type is ignored from output, input, and argument lists; fields named by response_field or batch.entity_field must be exposed as output and are rejected when ignored, while request wiring named by bindings.request_field or batch.key_field does not need to be exposed."},
	{message: "graphql.GraphqlEnumOptions", field: "name", handling: optionHandlingUsed, note: "Overrides the generated GraphQL enum type name."},

	// GraphqlEnumValueOptions
	{message: "graphql.GraphqlEnumValueOptions", field: "ignore", handling: optionHandlingUsed, note: "Omits the enum value from the generated enum."},

	// GraphqlRpcOptions
	{message: "graphql.GraphqlRpcOptions", field: "ignore", handling: optionHandlingUsed, note: "Keeps the RPC out of the GraphQL schema."},
	{message: "graphql.GraphqlRpcOptions", field: "batch", handling: optionHandlingUsed, note: "Declares the RPC as a batch loader for lookup fields and object-type fields; a Query or Mutation field on the same RPC without federation.lookup calls the RPC directly with normal arguments and return values, so it does not use batch."},
	{message: "graphql.GraphqlRpcOptions", field: "resolvers", handling: optionHandlingUsed, note: "Declares the GraphQL fields the RPC resolves, including lookup fields declared with federation.lookup."},

	// GraphqlRpcResolver
	{message: "graphql.GraphqlRpcResolver", field: "parent", handling: optionHandlingUsed, note: "Selects Query, Mutation, or the object type the field is added to."},
	{message: "graphql.GraphqlRpcResolver", field: "field", handling: optionHandlingUsed, note: "Sets the GraphQL field name; defaults to the camelCase RPC name."},
	{message: "graphql.GraphqlRpcResolver", field: "bindings", handling: optionHandlingUsed, note: "Maps parent field values to request fields and hides bound request fields from arguments; a named request_field is runtime wiring and does not need to be exposed as input, so ignore, Output only, or an ignored input type is allowed."},
	{message: "graphql.GraphqlRpcResolver", field: "response_field", handling: optionHandlingUsed, note: "Selects the response message field whose type or value the GraphQL field returns, including the entity of a Get-form lookup; it must be exposed as an output field and is rejected when its field or type is ignored."},
	{message: "graphql.GraphqlRpcResolver", field: "federation", handling: optionHandlingUsed, note: "Reads the nested federation options (lookup and internal) for the resolver."},

	// GraphqlRpcBinding
	{message: "graphql.GraphqlRpcBinding", field: "request_field", handling: optionHandlingUsed, note: "Names the request field filled from the parent value."},
	{message: "graphql.GraphqlRpcBinding", field: "parent_field", handling: optionHandlingUsed, note: "Names the parent field whose value fills the request field."},

	// GraphqlRpcResolverFederationOptions
	{message: "graphql.GraphqlRpcResolverFederationOptions", field: "lookup", handling: optionHandlingUsed, note: "Declares the Query field as a lookup of the returned entity; the RPC is validated as a Get-form or BatchGet-form lookup."},
	{message: "graphql.GraphqlRpcResolverFederationOptions", field: "internal", handling: optionHandlingUsed, note: "Marks a lookup field as internal; rejected when lookup is false."},

	// GraphqlRpcBatchOptions
	{message: "graphql.GraphqlRpcBatchOptions", field: "key_field", handling: optionHandlingUsed, note: "Names the repeated request field carrying the batch keys; it is runtime wiring and does not need to be exposed as input, so ignore, Output only, or an ignored input type is allowed."},
	{message: "graphql.GraphqlRpcBatchOptions", field: "entity_field", handling: optionHandlingUsed, note: "Names the repeated response field carrying the batch results; it must be exposed as an output field (not ignored, Input only, or an ignored message or enum type)."},
	{message: "graphql.GraphqlRpcBatchOptions", field: "entity_key", handling: optionHandlingUsed, note: "Names the entity field used to match results to keys."},
	{message: "graphql.GraphqlRpcBatchOptions", field: "group", handling: optionHandlingUsed, note: "Makes a batch object field return a list of matching entities."},
	{message: "graphql.GraphqlRpcBatchOptions", field: "max_batch_size", handling: optionHandlingUsed, note: "Limits how many keys one batch RPC call sends; 0 means unlimited."},
}
