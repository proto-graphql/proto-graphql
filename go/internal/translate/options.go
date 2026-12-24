package translate

import (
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
}

// readOptions re-decodes src into dst. Descriptors compiled in-process may hold
// custom options as dynamic messages, which the generated getters cannot read
// directly; the round trip converts them to the generated option types.
func readOptions(src protoreflect.ProtoMessage, dst proto.Message) bool {
	if src == nil {
		return false
	}
	b, err := proto.Marshal(src)
	if err != nil {
		return false
	}
	return proto.Unmarshal(b, dst) == nil
}

func schemaOptionsOf(f protoreflect.FileDescriptor) *graphqlpb.GraphqlSchemaOptions {
	var options descriptorpb.FileOptions
	if !readOptions(f.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_Schema) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_Schema).(*graphqlpb.GraphqlSchemaOptions)
	return ext
}

func objectTypeOptionsOf(m protoreflect.MessageDescriptor) *graphqlpb.GraphqlObjectTypeOptions {
	var options descriptorpb.MessageOptions
	if !readOptions(m.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_ObjectType) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_ObjectType).(*graphqlpb.GraphqlObjectTypeOptions)
	return ext
}

func inputTypeOptionsOf(m protoreflect.MessageDescriptor) *graphqlpb.GraphqlInputTypeOptions {
	var options descriptorpb.MessageOptions
	if !readOptions(m.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_InputType) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_InputType).(*graphqlpb.GraphqlInputTypeOptions)
	return ext
}

func fieldOptionsOf(f protoreflect.FieldDescriptor) *graphqlpb.GraphqlFieldOptions {
	var options descriptorpb.FieldOptions
	if !readOptions(f.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_Field) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_Field).(*graphqlpb.GraphqlFieldOptions)
	return ext
}

func oneofOptionsOf(o protoreflect.OneofDescriptor) *graphqlpb.GraphqlOneofOptions {
	var options descriptorpb.OneofOptions
	if !readOptions(o.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_Oneof) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_Oneof).(*graphqlpb.GraphqlOneofOptions)
	return ext
}

func enumTypeOptionsOf(e protoreflect.EnumDescriptor) *graphqlpb.GraphqlEnumOptions {
	var options descriptorpb.EnumOptions
	if !readOptions(e.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_EnumType) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_EnumType).(*graphqlpb.GraphqlEnumOptions)
	return ext
}

func enumValueOptionsOf(v protoreflect.EnumValueDescriptor) *graphqlpb.GraphqlEnumValueOptions {
	var options descriptorpb.EnumValueOptions
	if !readOptions(v.Options(), &options) {
		return nil
	}
	if !proto.HasExtension(&options, graphqlpb.E_EnumValue) {
		return nil
	}
	ext, _ := proto.GetExtension(&options, graphqlpb.E_EnumValue).(*graphqlpb.GraphqlEnumValueOptions)
	return ext
}

func fileDeprecated(f protoreflect.FileDescriptor) bool {
	var options descriptorpb.FileOptions
	if !readOptions(f.Options(), &options) {
		return false
	}
	return options.GetDeprecated()
}

func messageDeprecated(m protoreflect.MessageDescriptor) bool {
	var options descriptorpb.MessageOptions
	if !readOptions(m.Options(), &options) {
		return false
	}
	return options.GetDeprecated()
}

func fieldDeprecated(f protoreflect.FieldDescriptor) bool {
	var options descriptorpb.FieldOptions
	if !readOptions(f.Options(), &options) {
		return false
	}
	return options.GetDeprecated()
}

func enumDeprecated(e protoreflect.EnumDescriptor) bool {
	var options descriptorpb.EnumOptions
	if !readOptions(e.Options(), &options) {
		return false
	}
	return options.GetDeprecated()
}

func enumValueDeprecated(v protoreflect.EnumValueDescriptor) bool {
	var options descriptorpb.EnumValueOptions
	if !readOptions(v.Options(), &options) {
		return false
	}
	return options.GetDeprecated()
}
