package translate

import (
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/proto-graphql/proto-graphql/go/graphqlpb"
)

// Options are the plugin parameters that affect type translation.
type Options struct {
	// Scalars overrides the scalar mapping. Keys are proto scalar type names
	// ("int64", ...) or message full names ("google.type.Date", ...); values are
	// GraphQL scalar names.
	Scalars map[string]string
	// Shareable lists proto message full names whose GraphQL object types are
	// marked @shareable even without (graphql.object_type).federation.shareable.
	// Messages not used by the translated service are ignored.
	Shareable []string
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
