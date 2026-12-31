package graphqlconnect

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
)

type weightFieldKind string

const (
	weightFieldCount  weightFieldKind = "count"
	weightFieldSkip   weightFieldKind = "skip"
	weightFieldInline weightFieldKind = "inline"
)

type weightFieldRule struct {
	typ    string
	kind   weightFieldKind
	reason string
}

func weightFieldTable() map[string]map[string]weightFieldRule {
	return map[string]map[string]weightFieldRule{
		"QueryDocument": {
			"Operations": {typ: "ast.OperationList", kind: weightFieldCount},
			"Fragments":  {typ: "ast.FragmentDefinitionList", kind: weightFieldCount},
			"Position":   {typ: "*ast.Position", kind: weightFieldCount},
			"Comment":    {typ: "*ast.CommentGroup", kind: weightFieldCount},
		},
		"OperationDefinition": {
			"Description":         {typ: "string", kind: weightFieldCount},
			"Operation":           {typ: "ast.Operation", kind: weightFieldInline},
			"Name":                {typ: "string", kind: weightFieldCount},
			"VariableDefinitions": {typ: "ast.VariableDefinitionList", kind: weightFieldCount},
			"Directives":          {typ: "ast.DirectiveList", kind: weightFieldCount},
			"SelectionSet":        {typ: "ast.SelectionSet", kind: weightFieldCount},
			"Position":            {typ: "*ast.Position", kind: weightFieldCount},
			"Comment":             {typ: "*ast.CommentGroup", kind: weightFieldCount},
		},
		"FragmentDefinition": {
			"Description":        {typ: "string", kind: weightFieldCount},
			"Name":               {typ: "string", kind: weightFieldCount},
			"VariableDefinition": {typ: "ast.VariableDefinitionList", kind: weightFieldCount},
			"TypeCondition":      {typ: "string", kind: weightFieldCount},
			"Directives":         {typ: "ast.DirectiveList", kind: weightFieldCount},
			"SelectionSet":       {typ: "ast.SelectionSet", kind: weightFieldCount},
			"Definition":         {typ: "*ast.Definition", kind: weightFieldSkip, reason: "schema"},
			"Position":           {typ: "*ast.Position", kind: weightFieldCount},
			"Comment":            {typ: "*ast.CommentGroup", kind: weightFieldCount},
		},
		"VariableDefinition": {
			"Description":  {typ: "string", kind: weightFieldCount},
			"Variable":     {typ: "string", kind: weightFieldCount},
			"Type":         {typ: "*ast.Type", kind: weightFieldCount},
			"DefaultValue": {typ: "*ast.Value", kind: weightFieldCount},
			"Directives":   {typ: "ast.DirectiveList", kind: weightFieldCount},
			"Position":     {typ: "*ast.Position", kind: weightFieldCount},
			"Comment":      {typ: "*ast.CommentGroup", kind: weightFieldCount},
			"Definition":   {typ: "*ast.Definition", kind: weightFieldSkip, reason: "schema"},
			"Used":         {typ: "bool", kind: weightFieldInline},
		},
		"Field": {
			"Alias":            {typ: "string", kind: weightFieldCount},
			"Name":             {typ: "string", kind: weightFieldCount},
			"Arguments":        {typ: "ast.ArgumentList", kind: weightFieldCount},
			"Directives":       {typ: "ast.DirectiveList", kind: weightFieldCount},
			"SelectionSet":     {typ: "ast.SelectionSet", kind: weightFieldCount},
			"Position":         {typ: "*ast.Position", kind: weightFieldCount},
			"Comment":          {typ: "*ast.CommentGroup", kind: weightFieldCount},
			"Definition":       {typ: "*ast.FieldDefinition", kind: weightFieldCount},
			"ObjectDefinition": {typ: "*ast.Definition", kind: weightFieldSkip, reason: "schema"},
		},
		"FragmentSpread": {
			"Name":             {typ: "string", kind: weightFieldCount},
			"Directives":       {typ: "ast.DirectiveList", kind: weightFieldCount},
			"ObjectDefinition": {typ: "*ast.Definition", kind: weightFieldSkip, reason: "schema"},
			"Definition":       {typ: "*ast.FragmentDefinition", kind: weightFieldSkip, reason: "document"},
			"Position":         {typ: "*ast.Position", kind: weightFieldCount},
			"Comment":          {typ: "*ast.CommentGroup", kind: weightFieldCount},
		},
		"InlineFragment": {
			"TypeCondition":    {typ: "string", kind: weightFieldCount},
			"Directives":       {typ: "ast.DirectiveList", kind: weightFieldCount},
			"SelectionSet":     {typ: "ast.SelectionSet", kind: weightFieldCount},
			"ObjectDefinition": {typ: "*ast.Definition", kind: weightFieldSkip, reason: "schema"},
			"Position":         {typ: "*ast.Position", kind: weightFieldCount},
			"Comment":          {typ: "*ast.CommentGroup", kind: weightFieldCount},
		},
		"Argument": {
			"Name":     {typ: "string", kind: weightFieldCount},
			"Value":    {typ: "*ast.Value", kind: weightFieldCount},
			"Position": {typ: "*ast.Position", kind: weightFieldCount},
			"Comment":  {typ: "*ast.CommentGroup", kind: weightFieldCount},
		},
		"Directive": {
			"Name":             {typ: "string", kind: weightFieldCount},
			"Arguments":        {typ: "ast.ArgumentList", kind: weightFieldCount},
			"Position":         {typ: "*ast.Position", kind: weightFieldCount},
			"ParentDefinition": {typ: "*ast.Definition", kind: weightFieldSkip, reason: "schema"},
			"Definition":       {typ: "*ast.DirectiveDefinition", kind: weightFieldSkip, reason: "schema"},
			"Location":         {typ: "ast.DirectiveLocation", kind: weightFieldInline},
		},
		"Value": {
			"Raw":                    {typ: "string", kind: weightFieldCount},
			"Children":               {typ: "ast.ChildValueList", kind: weightFieldCount},
			"Kind":                   {typ: "ast.ValueKind", kind: weightFieldInline},
			"Position":               {typ: "*ast.Position", kind: weightFieldCount},
			"Comment":                {typ: "*ast.CommentGroup", kind: weightFieldCount},
			"Definition":             {typ: "*ast.Definition", kind: weightFieldSkip, reason: "schema"},
			"VariableDefinition":     {typ: "*ast.VariableDefinition", kind: weightFieldSkip, reason: "document"},
			"ExpectedType":           {typ: "*ast.Type", kind: weightFieldSkip, reason: "shared"},
			"ExpectedTypeHasDefault": {typ: "bool", kind: weightFieldInline},
		},
		"ChildValue": {
			"Name":     {typ: "string", kind: weightFieldCount},
			"Value":    {typ: "*ast.Value", kind: weightFieldCount},
			"Position": {typ: "*ast.Position", kind: weightFieldCount},
			"Comment":  {typ: "*ast.CommentGroup", kind: weightFieldCount},
		},
		"Type": {
			"NamedType": {typ: "string", kind: weightFieldCount},
			"Elem":      {typ: "*ast.Type", kind: weightFieldCount},
			"NonNull":   {typ: "bool", kind: weightFieldInline},
			"Position":  {typ: "*ast.Position", kind: weightFieldCount},
		},
		"Position": {
			"Start":  {typ: "int", kind: weightFieldInline},
			"End":    {typ: "int", kind: weightFieldInline},
			"Line":   {typ: "int", kind: weightFieldInline},
			"Column": {typ: "int", kind: weightFieldInline},
			"Src":    {typ: "*ast.Source", kind: weightFieldSkip, reason: "source"},
		},
		"Comment": {
			"Value":    {typ: "string", kind: weightFieldCount},
			"Position": {typ: "*ast.Position", kind: weightFieldCount},
		},
		"CommentGroup": {
			"List": {typ: "[]*ast.Comment", kind: weightFieldCount},
		},
		"Source": {
			"Name":    {typ: "string", kind: weightFieldInline},
			"Input":   {typ: "string", kind: weightFieldInline},
			"BuiltIn": {typ: "bool", kind: weightFieldInline},
		},
	}
}

func weightFieldTypes() map[string]reflect.Type {
	return map[string]reflect.Type{
		"QueryDocument":       reflect.TypeOf(ast.QueryDocument{}),
		"OperationDefinition": reflect.TypeOf(ast.OperationDefinition{}),
		"FragmentDefinition":  reflect.TypeOf(ast.FragmentDefinition{}),
		"VariableDefinition":  reflect.TypeOf(ast.VariableDefinition{}),
		"Field":               reflect.TypeOf(ast.Field{}),
		"FragmentSpread":      reflect.TypeOf(ast.FragmentSpread{}),
		"InlineFragment":      reflect.TypeOf(ast.InlineFragment{}),
		"Argument":            reflect.TypeOf(ast.Argument{}),
		"Directive":           reflect.TypeOf(ast.Directive{}),
		"Value":               reflect.TypeOf(ast.Value{}),
		"ChildValue":          reflect.TypeOf(ast.ChildValue{}),
		"Type":                reflect.TypeOf(ast.Type{}),
		"Position":            reflect.TypeOf(ast.Position{}),
		"Comment":             reflect.TypeOf(ast.Comment{}),
		"CommentGroup":        reflect.TypeOf(ast.CommentGroup{}),
		"Source":              reflect.TypeOf(ast.Source{}),
	}
}

func TestQueryDocumentWeightFieldTableMatchesReflection(t *testing.T) {
	table := weightFieldTable()
	types := weightFieldTypes()
	if len(table) != len(types) {
		t.Fatalf("table has %d types, want %d", len(table), len(types))
	}
	for name, typ := range types {
		fields, ok := table[name]
		if !ok {
			t.Fatalf("type %s missing from table", name)
		}
		if len(fields) != typ.NumField() {
			t.Fatalf("type %s table has %d fields, reflection has %d", name, len(fields), typ.NumField())
		}
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			rule, ok := fields[field.Name]
			if !ok {
				t.Fatalf("%s.%s missing from table", name, field.Name)
			}
			if rule.typ != field.Type.String() {
				t.Fatalf("%s.%s type = %s, want %s", name, field.Name, field.Type, rule.typ)
			}
			if rule.kind == weightFieldSkip && rule.reason == "" {
				t.Fatalf("%s.%s has no skip reason", name, field.Name)
			}
		}
	}
}

func collectWeightProbeValues(v reflect.Value, allowed map[reflect.Type]bool, seen map[uintptr]bool, out map[reflect.Type]reflect.Value) {
	if !v.IsValid() {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() || !allowed[v.Type().Elem()] {
			return
		}
		ptr := v.Pointer()
		if seen[ptr] {
			return
		}
		seen[ptr] = true
		if _, ok := out[v.Type().Elem()]; !ok {
			out[v.Type().Elem()] = v
		}
		collectWeightProbeValues(v.Elem(), allowed, seen, out)
	case reflect.Struct:
		if !allowed[v.Type()] {
			return
		}
		for i := 0; i < v.NumField(); i++ {
			collectWeightProbeValues(v.Field(i), allowed, seen, out)
		}
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			collectWeightProbeValues(v.Index(i), allowed, seen, out)
		}
	case reflect.Interface:
		if !v.IsNil() {
			collectWeightProbeValues(v.Elem(), allowed, seen, out)
		}
	}
}

func TestQueryDocumentWeightCountsTableFields(t *testing.T) {
	schema := weightShapeSchema(t)
	query := commentsEverywhereQuery()
	doc, errs := gqlparser.LoadQuery(schema, query)
	if len(errs) > 0 {
		t.Fatalf("LoadQuery: %v", errs)
	}

	table := weightFieldTable()
	types := weightFieldTypes()
	allowed := make(map[reflect.Type]bool, len(types))
	for _, typ := range types {
		allowed[typ] = true
	}
	probes := map[reflect.Type]reflect.Value{}
	collectWeightProbeValues(reflect.ValueOf(doc), allowed, map[uintptr]bool{}, probes)
	for name, typ := range types {
		if _, ok := probes[typ]; !ok {
			t.Fatalf("no probe value found for %s", name)
		}
	}

	base := queryDocumentWeight(query, doc)
	for typeName, fields := range table {
		typ := types[typeName]
		elem := probes[typ].Elem()
		names := make([]string, 0, len(fields))
		for name := range fields {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, fieldName := range names {
			rule := fields[fieldName]
			if typeName == "Field" && fieldName == "Definition" {
				continue
			}
			field := elem.FieldByName(fieldName)
			if !field.IsValid() || !field.CanSet() {
				t.Fatalf("%s.%s is not settable", typeName, fieldName)
			}
			label := typeName + "." + fieldName
			switch rule.kind {
			case weightFieldCount:
				switch field.Kind() {
				case reflect.String:
					old := field.String()
					field.SetString(old + strings.Repeat("x", 16))
					got := queryDocumentWeight(query, doc)
					field.SetString(old)
					if got <= base {
						t.Fatalf("%s (count): weight %d did not grow from %d", label, got, base)
					}
				case reflect.Slice:
					old := reflect.ValueOf(field.Interface())
					grown := reflect.MakeSlice(old.Type(), old.Len(), old.Cap()+4)
					reflect.Copy(grown, old)
					field.Set(grown)
					got := queryDocumentWeight(query, doc)
					field.Set(old)
					if got <= base {
						t.Fatalf("%s (count): weight %d did not grow from %d", label, got, base)
					}
				case reflect.Pointer:
					old := reflect.ValueOf(field.Interface())
					if old.IsNil() {
						field.Set(reflect.New(old.Type().Elem()))
						got := queryDocumentWeight(query, doc)
						field.Set(old)
						if got <= base {
							t.Fatalf("%s (count): weight %d did not grow from %d", label, got, base)
						}
					} else {
						field.Set(reflect.Zero(old.Type()))
						got := queryDocumentWeight(query, doc)
						field.Set(old)
						if got >= base {
							t.Fatalf("%s (count): weight %d did not shrink from %d", label, got, base)
						}
					}
				default:
					t.Fatalf("%s (count): unsupported kind %s", label, field.Kind())
				}
			case weightFieldSkip, weightFieldInline:
				switch field.Kind() {
				case reflect.Pointer:
					old := reflect.ValueOf(field.Interface())
					field.Set(reflect.New(old.Type().Elem()))
					got := queryDocumentWeight(query, doc)
					field.Set(old)
					if got != base {
						t.Fatalf("%s (%s): weight changed from %d to %d", label, rule.kind, base, got)
					}
				case reflect.String:
					old := field.String()
					field.SetString(old + strings.Repeat("x", 16))
					got := queryDocumentWeight(query, doc)
					field.SetString(old)
					if got != base {
						t.Fatalf("%s (%s): weight changed from %d to %d", label, rule.kind, base, got)
					}
				case reflect.Bool:
					old := field.Bool()
					field.SetBool(!old)
					got := queryDocumentWeight(query, doc)
					field.SetBool(old)
					if got != base {
						t.Fatalf("%s (%s): weight changed from %d to %d", label, rule.kind, base, got)
					}
				case reflect.Int:
					old := field.Int()
					field.SetInt(old + 123)
					got := queryDocumentWeight(query, doc)
					field.SetInt(old)
					if got != base {
						t.Fatalf("%s (%s): weight changed from %d to %d", label, rule.kind, base, got)
					}
				default:
					t.Fatalf("%s (%s): unsupported kind %s", label, rule.kind, field.Kind())
				}
			default:
				t.Fatalf("%s: unknown rule kind %q", label, rule.kind)
			}
		}
	}

	typenameDoc, typenameErrs := gqlparser.LoadQuery(schema, `{ item(id: "a") { __typename } }`)
	if len(typenameErrs) > 0 {
		t.Fatalf("LoadQuery __typename: %v", typenameErrs)
	}
	itemField := typenameDoc.Operations[0].SelectionSet[0].(*ast.Field)
	typenameField := itemField.SelectionSet[0].(*ast.Field)
	if typenameField.Name != "__typename" || typenameField.Definition == nil {
		t.Fatalf("__typename field definition = %v", typenameField.Definition)
	}
	typenameBase := queryDocumentWeight(`{ item(id: "a") { __typename } }`, typenameDoc)
	savedDefinition := typenameField.Definition
	typenameField.Definition = nil
	typenameWithout := queryDocumentWeight(`{ item(id: "a") { __typename } }`, typenameDoc)
	typenameField.Definition = savedDefinition
	if typenameWithout >= typenameBase {
		t.Fatalf("Field.Definition (count): weight %d did not shrink from %d", typenameWithout, typenameBase)
	}
}

func TestWeightFieldTableSummary(t *testing.T) {
	table := weightFieldTable()
	counts := map[string]int{}
	reasons := map[string]int{}
	for typeName, fields := range table {
		for fieldName, rule := range fields {
			counts[string(rule.kind)]++
			if rule.kind == weightFieldSkip {
				reasons[rule.reason]++
				if strings.Contains(rule.reason, " ") {
					t.Fatalf("%s.%s skip reason %q is not one word", typeName, fieldName, rule.reason)
				}
			}
		}
	}
	total := 0
	for _, n := range counts {
		total += n
	}
	reasonParts := make([]string, 0, len(reasons))
	for reason, n := range reasons {
		reasonParts = append(reasonParts, fmt.Sprintf("%s=%d", reason, n))
	}
	sort.Strings(reasonParts)
	t.Logf("fields: total=%d count=%d inline=%d skip=%d (%s)", total, counts["count"], counts["inline"], counts["skip"], strings.Join(reasonParts, ","))
	if total == 0 || counts["count"] == 0 {
		t.Fatal("empty field table")
	}
}
