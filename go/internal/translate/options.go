package translate

import (
	"fmt"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/proto-graphql/proto-graphql/go/graphqlpb"
	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

// Options are the plugin parameters that affect type translation.
type Options struct {
	// Federation selects the subgraph protocol: "apollo2" for the Apollo
	// Federation 2 subgraph protocol or "graphql" for the experimental GraphQL
	// Federation specification (a draft). It is required.
	Federation string
	// Scalars overrides the scalar mapping. Keys are proto scalar type names
	// ("int64", ...) or message full names ("google.type.Date", ...); values are
	// GraphQL scalar names.
	Scalars map[string]string
	// Shareable lists proto message full names whose GraphQL object types are
	// marked @shareable even without (graphql.object_type).federation.shareable.
	// Messages not used by the translated service are ignored.
	Shareable []string
}

// OptionError describes one invalid value in Options.
type OptionError struct {
	// Option is "scalar", "shareable", or "federation".
	Option string
	// Key is the proto scalar type name for a scalar mapping or the message
	// full name for shareable.
	Key string
	// Value is the value written for the option: "<proto type>=<GraphQL scalar>"
	// for scalar, or the message full name for shareable.
	Value string
	// Reason explains why the value is invalid, without the "Options.Scalars:"
	// or "Options.Shareable:" prefix.
	Reason string
}

// ValidateOptions checks the values in opts that do not depend on a translated
// service. It returns one error per distinct problem in deterministic order.
func ValidateOptions(opts Options) []OptionError {
	var problems []OptionError
	scalarKeys := make([]string, 0, len(opts.Scalars))
	for key := range opts.Scalars {
		scalarKeys = append(scalarKeys, key)
	}
	sort.Strings(scalarKeys)
	for _, key := range scalarKeys {
		value := opts.Scalars[key]
		if !strings.Contains(key, ".") && !protoScalarNames[key] {
			problems = append(problems, OptionError{
				Option: "scalar",
				Key:    key,
				Value:  key + "=" + value,
				Reason: fmt.Sprintf("key %q is not a known proto scalar type name; use a proto scalar name or a message full name containing \".\"", key),
			})
		}
		if value == "" {
			problems = append(problems, OptionError{
				Option: "scalar",
				Key:    key,
				Value:  key + "=",
				Reason: fmt.Sprintf("value for %q is empty; provide a GraphQL scalar name", key),
			})
			continue
		}
		if reason := invalidGraphQLNameReason(value); reason != "" {
			problems = append(problems, OptionError{
				Option: "scalar",
				Key:    key,
				Value:  key + "=" + value,
				Reason: fmt.Sprintf("value %q for %q %s; use a valid GraphQL scalar name", value, key, reason),
			})
		} else if category, ok := scalarReservedTypeNames[value]; ok {
			problems = append(problems, OptionError{
				Option: "scalar",
				Key:    key,
				Value:  key + "=" + value,
				Reason: fmt.Sprintf("value %q for %q collides with a %s; use a different GraphQL scalar name", value, key, category),
			})
		}
	}
	switch opts.Federation {
	case ir.FederationGraphQL, ir.FederationApollo2:
	case "":
		problems = append(problems, OptionError{
			Option: "federation",
			Reason: "federation is required; set federation=apollo2 for the Apollo Federation 2 subgraph protocol or federation=graphql for the GraphQL Federation specification (experimental)",
		})
	default:
		problems = append(problems, OptionError{
			Option: "federation",
			Value:  opts.Federation,
			Reason: fmt.Sprintf("unknown federation dialect %q; set federation=apollo2 for the Apollo Federation 2 subgraph protocol or federation=graphql for the GraphQL Federation specification (experimental)", opts.Federation),
		})
	}
	shareable := append([]string(nil), opts.Shareable...)
	sort.Strings(shareable)
	for i, name := range shareable {
		if i > 0 && name == shareable[i-1] {
			continue
		}
		if !validProtoFullName(name) {
			problems = append(problems, OptionError{
				Option: "shareable",
				Key:    name,
				Value:  name,
				Reason: fmt.Sprintf("%q is not a valid proto message full name; use a fully-qualified message name such as \"package.Message\"", name),
			})
		}
	}
	return problems
}

func (e OptionError) errorKey() string {
	switch e.Option {
	case "scalar":
		return fmt.Sprintf("Options.Scalars[%q]", e.Key)
	case "federation":
		return "Options.Federation"
	default:
		return fmt.Sprintf("Options.Shareable[%q]", e.Key)
	}
}

func (e OptionError) translationMessage() string {
	switch e.Option {
	case "scalar":
		return "Options.Scalars: " + e.Reason
	case "federation":
		return "Options.Federation: " + e.Reason
	default:
		return "Options.Shareable: " + e.Reason
	}
}

// validateOptions records invalid option values and builds the shareable
// lookup used when object types are created.
func (t *Translator) validateOptions(opts Options) {
	for _, problem := range ValidateOptions(opts) {
		t.addError(problem.errorKey(), "%s", problem.translationMessage())
	}
	for _, name := range opts.Shareable {
		if validProtoFullName(name) {
			t.shareableOptions[name] = true
		}
	}
}

// readOptions re-decodes src into dst. Descriptors compiled in-process may hold
// custom options as dynamic messages, which the generated getters cannot read
// directly; the round trip converts them to the generated option types.
func readOptions(src protoreflect.ProtoMessage, dst proto.Message) error {
	if src == nil {
		return nil
	}
	m := src.ProtoReflect()
	if m == nil || !m.IsValid() {
		return nil
	}
	b, err := proto.Marshal(src)
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return nil
	}
	return proto.Unmarshal(b, dst)
}

func (t *Translator) decodeOptions(key string, src protoreflect.ProtoMessage, dst proto.Message) bool {
	if err := readOptions(src, dst); err != nil {
		detail := strings.Join(strings.Fields(err.Error()), " ")
		t.addError(key, "%s: failed to decode proto options: %s; check the custom option definitions and recompile the proto files", key, detail)
		return false
	}
	return true
}

func (t *Translator) schemaOptions(f protoreflect.FileDescriptor) *graphqlpb.GraphqlSchemaOptions {
	var options descriptorpb.FileOptions
	if !t.decodeOptions(f.Path(), f.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_Schema) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_Schema).(*graphqlpb.GraphqlSchemaOptions)
	return ext
}

func (t *Translator) objectTypeOptions(m protoreflect.MessageDescriptor) *graphqlpb.GraphqlObjectTypeOptions {
	var options descriptorpb.MessageOptions
	if !t.decodeOptions(string(m.FullName()), m.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_ObjectType) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_ObjectType).(*graphqlpb.GraphqlObjectTypeOptions)
	return ext
}

func (t *Translator) inputTypeOptions(m protoreflect.MessageDescriptor) *graphqlpb.GraphqlInputTypeOptions {
	var options descriptorpb.MessageOptions
	if !t.decodeOptions(string(m.FullName()), m.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_InputType) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_InputType).(*graphqlpb.GraphqlInputTypeOptions)
	return ext
}

func (t *Translator) fieldOptions(f protoreflect.FieldDescriptor) *graphqlpb.GraphqlFieldOptions {
	var options descriptorpb.FieldOptions
	if !t.decodeOptions(string(f.FullName()), f.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_Field) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_Field).(*graphqlpb.GraphqlFieldOptions)
	return ext
}

func (t *Translator) oneofOptions(o protoreflect.OneofDescriptor) *graphqlpb.GraphqlOneofOptions {
	var options descriptorpb.OneofOptions
	if !t.decodeOptions(string(o.FullName()), o.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_Oneof) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_Oneof).(*graphqlpb.GraphqlOneofOptions)
	return ext
}

func (t *Translator) enumTypeOptions(e protoreflect.EnumDescriptor) *graphqlpb.GraphqlEnumOptions {
	var options descriptorpb.EnumOptions
	if !t.decodeOptions(string(e.FullName()), e.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_EnumType) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_EnumType).(*graphqlpb.GraphqlEnumOptions)
	return ext
}

func (t *Translator) enumValueOptions(v protoreflect.EnumValueDescriptor) *graphqlpb.GraphqlEnumValueOptions {
	var options descriptorpb.EnumValueOptions
	if !t.decodeOptions(string(v.FullName()), v.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_EnumValue) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_EnumValue).(*graphqlpb.GraphqlEnumValueOptions)
	return ext
}

func (t *Translator) fileDeprecated(f protoreflect.FileDescriptor) bool {
	var options descriptorpb.FileOptions
	if !t.decodeOptions(f.Path(), f.Options(), &options) {
		return false
	}
	return options.GetDeprecated()
}

func (t *Translator) messageDeprecated(m protoreflect.MessageDescriptor) bool {
	var options descriptorpb.MessageOptions
	if !t.decodeOptions(string(m.FullName()), m.Options(), &options) {
		return false
	}
	return options.GetDeprecated()
}

func (t *Translator) fieldDeprecated(f protoreflect.FieldDescriptor) bool {
	var options descriptorpb.FieldOptions
	if !t.decodeOptions(string(f.FullName()), f.Options(), &options) {
		return false
	}
	return options.GetDeprecated()
}

func (t *Translator) enumDeprecated(e protoreflect.EnumDescriptor) bool {
	var options descriptorpb.EnumOptions
	if !t.decodeOptions(string(e.FullName()), e.Options(), &options) {
		return false
	}
	return options.GetDeprecated()
}

func (t *Translator) enumValueDeprecated(v protoreflect.EnumValueDescriptor) bool {
	var options descriptorpb.EnumValueOptions
	if !t.decodeOptions(string(v.FullName()), v.Options(), &options) {
		return false
	}
	return options.GetDeprecated()
}

func (t *Translator) methodOptions(m protoreflect.MethodDescriptor) *graphqlpb.GraphqlRpcOptions {
	var options descriptorpb.MethodOptions
	if !t.decodeOptions(string(m.FullName()), m.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_Rpc) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_Rpc).(*graphqlpb.GraphqlRpcOptions)
	return ext
}

func (t *Translator) methodDeprecated(m protoreflect.MethodDescriptor) bool {
	var options descriptorpb.MethodOptions
	if !t.decodeOptions(string(m.FullName()), m.Options(), &options) {
		return false
	}
	return options.GetDeprecated()
}
