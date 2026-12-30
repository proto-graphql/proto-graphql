// Package graphqlconnectgen implements protoc-gen-graphqlconnect, which embeds
// the translated IR of each annotated proto service in Go code and writes the
// source schema SDL of each subgraph to a file next to that code.
package graphqlconnectgen

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
	"github.com/proto-graphql/proto-graphql/go/internal/sdl"
	"github.com/proto-graphql/proto-graphql/go/internal/translate"
)

const (
	graphqlconnectImportPath = protogen.GoImportPath("github.com/proto-graphql/proto-graphql/go/graphqlconnect")
	generatedFileSuffix      = ".graphqlconnect.go"
	sdlFileSuffix            = ".graphql"
	packageNameSuffix        = "graphqlconnect"
	supportedFeatures        = uint64(pluginpb.CodeGeneratorResponse_FEATURE_PROTO3_OPTIONAL)
)

// Generate runs protoc-gen-graphqlconnect for req and returns the response.
// Plugin argument and translation errors are reported in the response error.
func Generate(req *pluginpb.CodeGeneratorRequest) *pluginpb.CodeGeneratorResponse {
	if err := checkSupportedParameters(req.GetParameter()); err != nil {
		return errorResponse(err)
	}
	opts := &pluginOptions{scalars: map[string]string{}}
	gen, err := (protogen.Options{ParamFunc: opts.setParam}).New(req)
	if err != nil {
		return errorResponse(err)
	}
	gen.SupportedFeatures = supportedFeatures
	translateOpts := translate.Options{Federation: opts.federation, Scalars: opts.scalars, Shareable: opts.shareable}
	if err := optionErrors(opts, translateOpts); err != nil {
		gen.Error(err)
		return gen.Response()
	}
	if err := generate(gen, translateOpts); err != nil {
		gen.Error(err)
	}
	return gen.Response()
}

func errorResponse(err error) *pluginpb.CodeGeneratorResponse {
	return &pluginpb.CodeGeneratorResponse{
		Error:             proto.String(err.Error()),
		SupportedFeatures: proto.Uint64(supportedFeatures),
	}
}

// checkSupportedParameters rejects parameters that protogen handles itself but
// this plugin does not support, before protogen can act on them.
func checkSupportedParameters(parameter string) error {
	var errs []string
	for _, param := range strings.Split(parameter, ",") {
		name, _, _ := strings.Cut(param, "=")
		if name == "" {
			continue
		}
		switch {
		case name == "paths", name == "module", name == "scalar", name == "shareable", name == "federation":
		case strings.HasPrefix(name, "M"):
		default:
			errs = append(errs, fmt.Sprintf("unsupported plugin argument %q", name))
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return errors.New(strings.Join(errs, "\n"))
}

type pluginOptions struct {
	scalars       map[string]string
	shareable     []string
	federation    string
	federationSet bool
	errs          []string
}

func (o *pluginOptions) setParam(name, value string) error {
	switch name {
	case "scalar":
		protoType, scalarName, ok := strings.Cut(value, "=")
		if !ok {
			o.errs = append(o.errs, fmt.Sprintf("scalar=%s: expected scalar=<proto type>=<GraphQL scalar>", value))
			return nil
		}
		if protoType == "" || scalarName == "" {
			o.errs = append(o.errs, fmt.Sprintf("scalar=%s: both the proto type and the GraphQL scalar name must be non-empty", value))
			return nil
		}
		if prev, ok := o.scalars[protoType]; ok && prev != scalarName {
			o.errs = append(o.errs, fmt.Sprintf("scalar=%s: scalar type %q is already mapped to %q", value, protoType, prev))
			return nil
		}
		o.scalars[protoType] = scalarName
	case "shareable":
		o.shareable = append(o.shareable, value)
	case "federation":
		if value == "" {
			o.errs = append(o.errs, "federation=: value is empty; set federation=apollo2 for the Apollo Federation 2 subgraph protocol or federation=graphql for the GraphQL Federation specification (experimental)")
			o.federationSet = true
			return nil
		}
		if o.federationSet && o.federation != value {
			o.errs = append(o.errs, fmt.Sprintf("federation=%s: federation dialect is already set to %q", value, o.federation))
			return nil
		}
		o.federation = value
		o.federationSet = true
	default:
		o.errs = append(o.errs, fmt.Sprintf("unsupported plugin argument %q", name))
	}
	return nil
}

// optionErrors reports invalid option values once each, independent of the
// number of services in the request.
func optionErrors(opts *pluginOptions, translateOpts translate.Options) error {
	var errs []string
	seen := map[string]bool{}
	add := func(msg string) {
		if seen[msg] {
			return
		}
		seen[msg] = true
		errs = append(errs, msg)
	}
	for _, msg := range opts.errs {
		add(msg)
	}
	for _, problem := range translate.ValidateOptions(translateOpts) {
		if problem.Option == "federation" && opts.federationSet && opts.federation == "" {
			continue
		}
		if problem.Option == "federation" {
			if problem.Value == "" {
				add("federation: " + problem.Reason)
			} else {
				add(fmt.Sprintf("federation=%s: %s", problem.Value, problem.Reason))
			}
			continue
		}
		add(fmt.Sprintf("%s=%s: %s", problem.Option, problem.Value, problem.Reason))
	}
	if len(errs) == 0 {
		return nil
	}
	return errors.New(strings.Join(errs, "\n"))
}

type outputFile struct {
	sourcePath  string
	packageName string
	importPath  protogen.GoImportPath
	dir         string
	filename    string
	services    []outputService
}

type outputService struct {
	goName     string
	fullName   string
	federation string
	json       string
	sdl        string
}

func generate(gen *protogen.Plugin, opts translate.Options) error {
	var errs []string
	var outputs []outputFile
	for _, file := range gen.Files {
		if !file.Generate {
			continue
		}
		packageName := string(file.GoPackageName) + packageNameSuffix
		var services []outputService
		for _, svc := range file.Services {
			subgraph, err := translate.Service(svc.Desc, opts)
			if err != nil {
				errs = append(errs, err.Error())
				continue
			}
			if !hasGraphQLContent(subgraph) {
				continue
			}
			encoded, err := ir.Encode(subgraph)
			if err != nil {
				return err
			}
			embedded, err := ir.Decode(encoded)
			if err != nil {
				return err
			}
			services = append(services, outputService{
				goName:     svc.GoName,
				fullName:   string(svc.Desc.FullName()),
				federation: subgraph.Federation,
				json:       encoded,
				sdl:        sdl.Print(embedded),
			})
		}
		if len(services) == 0 {
			continue
		}
		prefix := path.Clean(filepath.ToSlash(file.GeneratedFilenamePrefix))
		dir := path.Join(path.Dir(prefix), packageName)
		outputs = append(outputs, outputFile{
			sourcePath:  file.Desc.Path(),
			packageName: packageName,
			importPath:  protogen.GoImportPath(path.Join(string(file.GoImportPath), packageName)),
			dir:         dir,
			filename:    path.Join(dir, path.Base(prefix)) + generatedFileSuffix,
			services:    services,
		})
	}
	errs = append(errs, outputPathCollisionErrors(outputs)...)
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "\n"))
	}
	for _, out := range outputs {
		writeFile(gen, out)
	}
	return nil
}

func sdlPath(out outputFile, svc outputService) string {
	return path.Join(out.dir, svc.fullName+sdlFileSuffix)
}

type outputPathClaim struct {
	path       string
	owner      string
	sourcePath string
	sdl        bool
}

// outputPathCollisionErrors reports output paths shared by Go files or SDL
// files, comparing paths without regard to case because case-insensitive
// filesystems treat differently cased paths as the same file. The check runs
// before any file is written so that no output can be silently overwritten.
func outputPathCollisionErrors(outputs []outputFile) []string {
	var claims []outputPathClaim
	for _, out := range outputs {
		claims = append(claims, outputPathClaim{
			path:       out.filename,
			owner:      "proto file " + out.sourcePath,
			sourcePath: out.sourcePath,
		})
		for _, svc := range out.services {
			claims = append(claims, outputPathClaim{
				path:       sdlPath(out, svc),
				owner:      fmt.Sprintf("service %s in proto file %s", svc.fullName, out.sourcePath),
				sourcePath: out.sourcePath,
				sdl:        true,
			})
		}
	}
	sort.SliceStable(claims, func(i, j int) bool {
		li, lj := strings.ToLower(claims[i].path), strings.ToLower(claims[j].path)
		if li != lj {
			return li < lj
		}
		if claims[i].path != claims[j].path {
			return claims[i].path < claims[j].path
		}
		return claims[i].owner < claims[j].owner
	})
	var errs []string
	for i := 0; i < len(claims); {
		j := i + 1
		key := strings.ToLower(claims[i].path)
		for j < len(claims) && strings.ToLower(claims[j].path) == key {
			j++
		}
		if j-i > 1 {
			errs = append(errs, outputPathCollisionMessage(claims[i:j]))
		}
		i = j
	}
	return errs
}

func outputPathCollisionMessage(claims []outputPathClaim) string {
	pathCounts := map[string]int{}
	for _, claim := range claims {
		pathCounts[claim.path]++
	}
	var collision string
	switch {
	case len(pathCounts) == 1:
		var owners []string
		for _, claim := range claims {
			owners = append(owners, claim.owner)
		}
		collision = fmt.Sprintf("output file %q is generated by %s", claims[0].path, strings.Join(owners, " and "))
	default:
		var entries []string
		for _, claim := range claims {
			entries = append(entries, fmt.Sprintf("%q (%s)", claim.path, claim.owner))
		}
		hasExactDuplicate := false
		for _, count := range pathCounts {
			if count > 1 {
				hasExactDuplicate = true
				break
			}
		}
		if hasExactDuplicate {
			collision = fmt.Sprintf("output files %s have the same path or differ only in case (output paths are compared case-insensitively)", strings.Join(entries, " and "))
		} else {
			collision = fmt.Sprintf("output files %s differ only in case (output paths are compared case-insensitively)", strings.Join(entries, " and "))
		}
	}
	return collision + "; " + outputPathCollisionGuidance(claims) + " so the output paths differ"
}

// outputPathCollisionGuidance returns guidance for a set of colliding output
// claims. Go output paths end in .graphqlconnect.go and SDL output paths end in
// .graphql, so a collision group contains only Go files or only SDL files.
func outputPathCollisionGuidance(claims []outputPathClaim) string {
	if !claims[0].sdl {
		return "rename one of the proto files or change its go_package"
	}
	for _, claim := range claims {
		if claim.sourcePath != claims[0].sourcePath {
			return "rename one of the services or change the go_package of one of the proto files"
		}
	}
	return "rename one of the services"
}

func hasGraphQLContent(s *ir.Subgraph) bool {
	return len(s.Query) > 0 || len(s.Mutation) > 0 || len(s.Objects) > 0
}

func writeFile(gen *protogen.Plugin, out outputFile) {
	g := gen.NewGeneratedFile(out.filename, out.importPath)
	g.P("// Code generated by protoc-gen-graphqlconnect. DO NOT EDIT.")
	g.P("//")
	g.P("// Source: ", out.sourcePath)
	g.P()
	g.P("package ", out.packageName)
	g.P()
	for i, svc := range out.services {
		if i > 0 {
			g.P()
		}
		g.P("// ", svc.goName, "Subgraph is the GraphQL subgraph of the ", svc.fullName, " service.")
		// Backticks delimit the raw string literal, and Go rejects U+FEFF
		// except at the start of a source file. Both characters appear only
		// inside JSON strings, so JSON escapes preserve the definition's value.
		definition := strings.NewReplacer("`", `\u0060`, "\ufeff", `\ufeff`).Replace(svc.json)
		g.P("var ", svc.goName, "Subgraph = ", g.QualifiedGoIdent(graphqlconnectImportPath.Ident("NewSubgraph")), "(`", definition, "`)")
	}
	for _, svc := range out.services {
		writeSDLFile(gen, out, svc)
	}
}

func writeSDLFile(gen *protogen.Plugin, out outputFile, svc outputService) {
	g := gen.NewGeneratedFile(sdlPath(out, svc), "")
	content := strings.Join([]string{
		"# Code generated by protoc-gen-graphqlconnect. DO NOT EDIT.",
		"#",
		"# Source: " + out.sourcePath,
		"# Service: " + svc.fullName,
		"# Federation: " + svc.federation,
		"",
		svc.sdl,
	}, "\n")
	g.P(strings.TrimSuffix(content, "\n"))
}
