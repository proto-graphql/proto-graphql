package translate

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/graphqlpb"
)

func TestOptionAuditTableMatchesSchemaOptions(t *testing.T) {
	descriptorFields := schemaOptionFields()
	table := map[string]optionAuditEntry{}
	for _, entry := range optionAuditTable {
		key := entry.key()
		if _, exists := table[key]; exists {
			t.Errorf("duplicate option audit entry for %s", key)
		}
		table[key] = entry
		if strings.TrimSpace(entry.note) == "" {
			t.Errorf("option audit entry %s requires a note", key)
		}
		switch entry.handling {
		case optionHandlingUsed, optionHandlingError:
		case optionHandlingNoop:
			if strings.TrimSpace(entry.note) == "" {
				t.Errorf("no-op option audit entry %s requires a reason", key)
			}
		default:
			t.Errorf("option audit entry %s has handling %q; must be %q, %q, or %q", key, entry.handling, optionHandlingUsed, optionHandlingError, optionHandlingNoop)
		}
	}
	for key := range descriptorFields {
		if _, ok := table[key]; !ok {
			t.Errorf("schema.proto option field %s is missing from optionAuditTable", key)
		}
	}
	for key := range table {
		if !descriptorFields[key] {
			t.Errorf("optionAuditTable entry %s is not a field of a schema.proto option message", key)
		}
	}
}

func schemaOptionFields() map[string]bool {
	roots := []protoreflect.MessageDescriptor{
		(&graphqlpb.GraphqlSchemaOptions{}).ProtoReflect().Descriptor(),
		(&graphqlpb.GraphqlObjectTypeOptions{}).ProtoReflect().Descriptor(),
		(&graphqlpb.GraphqlInputTypeOptions{}).ProtoReflect().Descriptor(),
		(&graphqlpb.GraphqlFieldOptions{}).ProtoReflect().Descriptor(),
		(&graphqlpb.GraphqlOneofOptions{}).ProtoReflect().Descriptor(),
		(&graphqlpb.GraphqlEnumOptions{}).ProtoReflect().Descriptor(),
		(&graphqlpb.GraphqlEnumValueOptions{}).ProtoReflect().Descriptor(),
		(&graphqlpb.GraphqlRpcOptions{}).ProtoReflect().Descriptor(),
	}
	fields := map[string]bool{}
	visited := map[protoreflect.FullName]bool{}
	var visit func(protoreflect.MessageDescriptor)
	visit = func(message protoreflect.MessageDescriptor) {
		if visited[message.FullName()] {
			return
		}
		visited[message.FullName()] = true
		for i := 0; i < message.Fields().Len(); i++ {
			field := message.Fields().Get(i)
			fields[string(message.FullName())+"."+string(field.Name())] = true
			if field.Kind() == protoreflect.MessageKind || field.Kind() == protoreflect.GroupKind {
				visit(field.Message())
			}
		}
	}
	for _, root := range roots {
		visit(root)
	}
	return fields
}
