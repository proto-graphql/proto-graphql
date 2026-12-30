// protoc-gen-graphqlconnect generates Go code that embeds the GraphQL subgraph
// definitions of annotated proto services and writes each subgraph's source
// schema SDL to a file next to that code.
package main

import (
	"fmt"
	"io"
	"os"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/proto-graphql/proto-graphql/go/internal/graphqlconnectgen"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "protoc-gen-graphqlconnect:", err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) > 0 {
		return fmt.Errorf("unknown argument %q (this program should be run by protoc, not directly)", args[0])
	}
	in, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	req := &pluginpb.CodeGeneratorRequest{}
	if err := proto.Unmarshal(in, req); err != nil {
		return err
	}
	out, err := proto.Marshal(graphqlconnectgen.Generate(req))
	if err != nil {
		return err
	}
	_, err = stdout.Write(out)
	return err
}
