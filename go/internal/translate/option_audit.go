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
	// optionHandlingUndecided marks an option whose handling is not settled yet
	// because it is silently ignored in some situation.
	optionHandlingUndecided optionHandling = "undecided"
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
	{message: "graphql.GraphqlSchemaOptions", field: "type_prefix", handling: optionHandlingUsed, note: "names.go gqlTypeName prefixes generated type names"},
	{message: "graphql.GraphqlSchemaOptions", field: "ignore_requests", handling: optionHandlingNoop, note: "Only types reachable from the service declarations are emitted, so ignoring request messages cannot change the output."},
	{message: "graphql.GraphqlSchemaOptions", field: "ignore_responses", handling: optionHandlingNoop, note: "Only types reachable from the service declarations are emitted, so ignoring response messages cannot change the output."},
	{message: "graphql.GraphqlSchemaOptions", field: "ignore", handling: optionHandlingUsed, note: "comments.go isIgnoredType checks the file option"},
	{message: "graphql.GraphqlSchemaOptions", field: "requests_as_inputs", handling: optionHandlingError, note: "translate.go checkFile rejects the option"},
	{message: "graphql.GraphqlSchemaOptions", field: "responses_as_payloads", handling: optionHandlingError, note: "translate.go checkFile rejects the option"},

	// GraphqlObjectTypeOptions
	{message: "graphql.GraphqlObjectTypeOptions", field: "ignore", handling: optionHandlingUsed, note: "comments.go isIgnoredType suppresses object and input types"},
	{message: "graphql.GraphqlObjectTypeOptions", field: "squash_union", handling: optionHandlingUsed, note: "translate.go resolveObjectMessageType and addObjectMessage emit a union"},
	{message: "graphql.GraphqlObjectTypeOptions", field: "interface", handling: optionHandlingError, note: "translate.go addInterfaceError rejects the option"},
	{message: "graphql.GraphqlObjectTypeOptions", field: "name", handling: optionHandlingUsed, note: "names.go gqlTypeName overrides the type name"},
	{message: "graphql.GraphqlObjectTypeOptions", field: "federation", handling: optionHandlingUsed, note: "federation.go entityKey and applyObjectFederation read the nested options"},

	// GraphqlObjectTypeFederationOptions
	{message: "graphql.GraphqlObjectTypeFederationOptions", field: "key", handling: optionHandlingUndecided, note: "Validated on messages emitted as object types, but ignored when the message is reached only as an input type (see the federation_input_only_entity_key golden)."},
	{message: "graphql.GraphqlObjectTypeFederationOptions", field: "shareable", handling: optionHandlingUsed, note: "federation.go applyObjectFederation marks the object type @shareable"},

	// GraphqlInputTypeOptions
	{message: "graphql.GraphqlInputTypeOptions", field: "no_partial", handling: optionHandlingNoop, note: "Partial input types are never generated, so suppressing them cannot change the output."},
	{message: "graphql.GraphqlInputTypeOptions", field: "ignore", handling: optionHandlingUsed, note: "comments.go isIgnoredInputType suppresses the input type"},

	// GraphqlFieldOptions
	{message: "graphql.GraphqlFieldOptions", field: "ignore", handling: optionHandlingUsed, note: "comments.go isIgnoredField omits the field"},
	{message: "graphql.GraphqlFieldOptions", field: "name", handling: optionHandlingUsed, note: "translate.go fieldName overrides output, input, and argument field names"},
	{message: "graphql.GraphqlFieldOptions", field: "skip_resolver", handling: optionHandlingError, note: "translate.go AddOutputField rejects the option on object output fields"},
	{message: "graphql.GraphqlFieldOptions", field: "id", handling: optionHandlingUsed, note: "translate.go resolveObjectFieldType and resolveInputFieldType map the field to ID"},
	{message: "graphql.GraphqlFieldOptions", field: "output_nullability", handling: optionHandlingUsed, note: "comments.go isRequiredField (output side) and federation.go referenceField read it"},
	{message: "graphql.GraphqlFieldOptions", field: "input_nullability", handling: optionHandlingUsed, note: "comments.go isRequiredField (input side) and federation.go collectEntityResolver read it"},
	{message: "graphql.GraphqlFieldOptions", field: "partial_input_nullability", handling: optionHandlingNoop, note: "Partial input types are never generated, so partial input nullability cannot change the output."},
	{message: "graphql.GraphqlFieldOptions", field: "federation", handling: optionHandlingUsed, note: "federation.go validateFieldReference reads the nested options"},

	// GraphqlFieldFederationOptions
	{message: "graphql.GraphqlFieldFederationOptions", field: "reference", handling: optionHandlingUsed, note: "federation.go validateFieldReference and referenceField read it"},

	// GraphqlReferenceOptions
	{message: "graphql.GraphqlReferenceOptions", field: "type", handling: optionHandlingUsed, note: "federation.go validateFieldReference and referenceField read it"},
	{message: "graphql.GraphqlReferenceOptions", field: "key", handling: optionHandlingUsed, note: "federation.go validateFieldReference and resolvePendingReferences read it"},
	{message: "graphql.GraphqlReferenceOptions", field: "name", handling: optionHandlingUsed, note: "federation.go validateFieldReference and referenceField read it"},

	// GraphqlOneofOptions
	{message: "graphql.GraphqlOneofOptions", field: "ignore", handling: optionHandlingUsed, note: "comments.go isIgnoredField and translate.go addObjectMessage and squashOneof read it"},

	// GraphqlEnumOptions
	{message: "graphql.GraphqlEnumOptions", field: "ignore", handling: optionHandlingUsed, note: "comments.go isIgnoredType omits the enum"},
	{message: "graphql.GraphqlEnumOptions", field: "name", handling: optionHandlingUsed, note: "names.go gqlTypeName overrides the enum name"},

	// GraphqlEnumValueOptions
	{message: "graphql.GraphqlEnumValueOptions", field: "ignore", handling: optionHandlingUsed, note: "comments.go isIgnoredField is checked in translate.go addEnum"},

	// GraphqlRpcOptions
	{message: "graphql.GraphqlRpcOptions", field: "ignore", handling: optionHandlingUsed, note: "service.go collectJobs skips the method"},
	{message: "graphql.GraphqlRpcOptions", field: "batch", handling: optionHandlingUndecided, note: "Used for object-type and entity resolvers, but ignored when a resolver's parent is Query or Mutation (see the service_batch_on_query golden)."},
	{message: "graphql.GraphqlRpcOptions", field: "resolvers", handling: optionHandlingUsed, note: "service.go collectJobs creates resolver jobs"},
	{message: "graphql.GraphqlRpcOptions", field: "federation", handling: optionHandlingUsed, note: "service.go collectJobs and federation.go collectEntityResolver read entity_resolver"},

	// GraphqlRpcResolver
	{message: "graphql.GraphqlRpcResolver", field: "parent", handling: optionHandlingUsed, note: "service.go validateJobNames and job routing read it"},
	{message: "graphql.GraphqlRpcResolver", field: "field", handling: optionHandlingUsed, note: "service.go resolverFieldName reads it"},
	{message: "graphql.GraphqlRpcResolver", field: "bindings", handling: optionHandlingUsed, note: "service.go processObjectJob, processBatchObjectJob, and argExclusions read it"},
	{message: "graphql.GraphqlRpcResolver", field: "response_field", handling: optionHandlingUsed, note: "service.go resolveResponse and prepareBatchJob read it"},

	// GraphqlRpcBinding
	{message: "graphql.GraphqlRpcBinding", field: "request_field", handling: optionHandlingUsed, note: "service.go processObjectJob, processBatchObjectJob, and argExclusions read it"},
	{message: "graphql.GraphqlRpcBinding", field: "parent_field", handling: optionHandlingUsed, note: "service.go processObjectJob, processBatchObjectJob, and lookupParentField read it"},

	// GraphqlRpcFederationOptions
	{message: "graphql.GraphqlRpcFederationOptions", field: "entity_resolver", handling: optionHandlingUsed, note: "service.go collectJobs and federation.go collectEntityResolver read it"},

	// GraphqlRpcBatchOptions
	{message: "graphql.GraphqlRpcBatchOptions", field: "key_field", handling: optionHandlingUsed, note: "federation.go validateBatchFields and service.go argExclusions read it"},
	{message: "graphql.GraphqlRpcBatchOptions", field: "entity_field", handling: optionHandlingUsed, note: "federation.go validateBatchFields and service.go prepareBatchJob read it"},
	{message: "graphql.GraphqlRpcBatchOptions", field: "entity_key", handling: optionHandlingUsed, note: "federation.go validateBatchFields and collectEntityResolver read it"},
	{message: "graphql.GraphqlRpcBatchOptions", field: "group", handling: optionHandlingUsed, note: "service.go processBatchObjectJob sets ir.Batch.Group and federation.go collectEntityResolver rejects it"},
	{message: "graphql.GraphqlRpcBatchOptions", field: "max_batch_size", handling: optionHandlingUsed, note: "service.go processBatchObjectJob and federation.go collectEntityResolver set ir.Batch.MaxBatchSize"},
}
