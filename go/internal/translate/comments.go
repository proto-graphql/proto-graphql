package translate

import (
	"regexp"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/proto-graphql/proto-graphql/go/graphqlpb"
)

var (
	behaviorSeparator = regexp.MustCompile(`\.\s+`)
	trailingPeriod    = regexp.MustCompile(`\.\s*$`)
)

func leadingComment(desc protoreflect.Descriptor) string {
	loc := desc.ParentFile().SourceLocations().ByDescriptor(desc)
	return strings.TrimSpace(loc.LeadingComments)
}

func description(desc protoreflect.Descriptor) string {
	return leadingComment(desc)
}

func behaviorComments(desc protoreflect.Descriptor) []string {
	parts := behaviorSeparator.Split(leadingComment(desc), 3)
	if len(parts) > 2 {
		parts = parts[:2]
	}
	var behaviors []string
	for _, part := range parts {
		part = trailingPeriod.ReplaceAllString(part, "")
		switch part {
		case "Required", "Input only", "Output only":
			behaviors = append(behaviors, part)
		}
	}
	return behaviors
}

func hasBehavior(desc protoreflect.Descriptor, behavior string) bool {
	for _, b := range behaviorComments(desc) {
		if b == behavior {
			return true
		}
	}
	return false
}

func isOutputOnlyField(desc protoreflect.Descriptor) bool {
	return hasBehavior(desc, "Output only")
}

func isInputOnlyField(desc protoreflect.Descriptor) bool {
	return hasBehavior(desc, "Input only")
}

type nullabilitySide int

const (
	outputNullability nullabilitySide = iota
	inputNullability
)

func isRequiredField(desc protoreflect.Descriptor, side nullabilitySide) bool {
	if fd, ok := desc.(protoreflect.FieldDescriptor); ok {
		options := fieldOptionsOf(fd)
		var nullability int32
		if side == outputNullability {
			nullability = int32(options.GetOutputNullability())
		} else {
			nullability = int32(options.GetInputNullability())
		}
		switch nullability {
		case int32(graphqlpb.Nullability_NON_NULL):
			return true
		case int32(graphqlpb.Nullability_NULLABLE):
			return false
		}
		if fd.ParentFile().Syntax() == protoreflect.Proto3 && fd.HasOptionalKeyword() {
			return false
		}
	}
	return hasRequiredLabel(desc)
}

func hasRequiredLabel(desc protoreflect.Descriptor) bool {
	if fd, ok := desc.(protoreflect.FieldDescriptor); ok {
		if fd.Cardinality() == protoreflect.Required ||
			(fd.Kind() != protoreflect.MessageKind && fd.Kind() != protoreflect.EnumKind) {
			return true
		}
	}
	return hasBehavior(desc, "Required")
}

func isIgnoredType(desc protoreflect.Descriptor) bool {
	if schemaOptionsOf(desc.ParentFile()).GetIgnore() {
		return true
	}
	switch d := desc.(type) {
	case protoreflect.MessageDescriptor:
		return objectTypeOptionsOf(d).GetIgnore()
	case protoreflect.EnumDescriptor:
		return enumTypeOptionsOf(d).GetIgnore()
	default:
		return false
	}
}

func isIgnoredInputType(m protoreflect.MessageDescriptor) bool {
	return isIgnoredType(m) || inputTypeOptionsOf(m).GetIgnore()
}

func isIgnoredField(desc protoreflect.Descriptor) bool {
	switch d := desc.(type) {
	case protoreflect.FieldDescriptor:
		if m := d.Message(); m != nil && isIgnoredType(m) {
			return true
		}
		if e := d.Enum(); e != nil && isIgnoredType(e) {
			return true
		}
		if o := d.ContainingOneof(); o != nil && !o.IsSynthetic() && isIgnoredField(o) {
			return true
		}
		return fieldOptionsOf(d).GetIgnore()
	case protoreflect.EnumValueDescriptor:
		return enumValueOptionsOf(d).GetIgnore()
	case protoreflect.OneofDescriptor:
		if m, ok := d.Parent().(protoreflect.MessageDescriptor); ok && isIgnoredType(m) {
			return true
		}
		if d.IsSynthetic() {
			return true
		}
		return oneofOptionsOf(d).GetIgnore()
	default:
		return false
	}
}

// deprecationReason returns the GraphQL @deprecated reason for desc, including
// the reasons inherited from the containing type, enum, or file.
func deprecationReason(desc protoreflect.Descriptor) string {
	source := deprecationSource(desc)
	if source == nil {
		return ""
	}
	switch d := source.(type) {
	case protoreflect.FileDescriptor:
		path := strings.TrimSuffix(d.Path(), ".proto")
		return path + ".proto is mark as deprecated."
	case protoreflect.MessageDescriptor:
		return string(d.FullName()) + " is mark as deprecated in a *.proto file."
	case protoreflect.EnumDescriptor:
		return string(d.FullName()) + " is mark as deprecated in a *.proto file."
	case protoreflect.FieldDescriptor:
		return string(d.Parent().FullName()) + "." + string(d.Name()) + " is mark as deprecated in a *.proto file."
	case protoreflect.OneofDescriptor:
		return string(d.Parent().FullName()) + "." + string(d.Name()) + " is mark as deprecated in a *.proto file."
	case protoreflect.EnumValueDescriptor:
		return string(d.Parent().FullName()) + "." + string(d.Name()) + " is mark as deprecated in a *.proto file."
	default:
		return ""
	}
}

func deprecationSource(desc protoreflect.Descriptor) protoreflect.Descriptor {
	switch d := desc.(type) {
	case protoreflect.FileDescriptor:
		if fileDeprecated(d) {
			return d
		}
		return nil
	case protoreflect.MessageDescriptor:
		if messageDeprecated(d) {
			return d
		}
		if parent := parentMessage(d); parent != nil {
			return deprecationSource(parent)
		}
		return deprecationSource(d.ParentFile())
	case protoreflect.EnumDescriptor:
		if enumDeprecated(d) {
			return d
		}
		if parent := parentMessage(d); parent != nil {
			return deprecationSource(parent)
		}
		return deprecationSource(d.ParentFile())
	case protoreflect.FieldDescriptor:
		if fieldDeprecated(d) {
			return d
		}
		parent := d.Parent().(protoreflect.MessageDescriptor)
		switch d.Kind() {
		case protoreflect.MessageKind, protoreflect.GroupKind:
			if source := deprecationSource(d.Message()); source != nil {
				return source
			}
		case protoreflect.EnumKind:
			if source := deprecationSource(d.Enum()); source != nil {
				return source
			}
		}
		return deprecationSource(parent)
	case protoreflect.OneofDescriptor:
		if d.Fields().Len() > 0 {
			allDeprecated := true
			for i := 0; i < d.Fields().Len(); i++ {
				if !fieldDeprecated(d.Fields().Get(i)) {
					allDeprecated = false
					break
				}
			}
			if allDeprecated {
				return d
			}
		}
		return deprecationSource(d.Parent())
	case protoreflect.EnumValueDescriptor:
		if enumValueDeprecated(d) {
			return d
		}
		return deprecationSource(d.Parent())
	default:
		return nil
	}
}
