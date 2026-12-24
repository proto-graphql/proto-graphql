package graphqlconnect

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

type fieldError struct {
	message    string
	extensions map[string]any
}

type rpcServerStream struct {
	request  proto.Message
	received bool
	response proto.Message
	sent     bool
}

func (s *rpcServerStream) Receive(msg any) error {
	if s.received {
		return io.EOF
	}
	s.received = true
	target, ok := msg.(proto.Message)
	if !ok {
		return fmt.Errorf("expected proto.Message, got %T", msg)
	}
	if target.ProtoReflect().Descriptor() == s.request.ProtoReflect().Descriptor() {
		proto.Reset(target)
		proto.Merge(target, s.request)
		return nil
	}
	b, err := proto.Marshal(s.request)
	if err != nil {
		return err
	}
	proto.Reset(target)
	if err := proto.Unmarshal(b, target); err != nil {
		return err
	}
	return nil
}

func (s *rpcServerStream) SendHeaders() error {
	return nil
}

func (s *rpcServerStream) Send(msg any) error {
	p, ok := msg.(proto.Message)
	if !ok {
		return fmt.Errorf("expected proto.Message, got %T", msg)
	}
	s.response = proto.Clone(p)
	s.sent = true
	return nil
}

func (ex *executor) callRPC(irField *ir.Field, req *dynamicpb.Message) (proto.Message, *fieldError) {
	proc := irField.Source.RPC.Procedure
	spec, ok := ex.c.specs[proc]
	if !ok {
		return nil, &fieldError{message: fmt.Sprintf("procedure %q is not registered on the Connect server", proc)}
	}
	info := &connect.CallInfo{
		Spec:             spec,
		PeerAddr:         ex.httpReq.RemoteAddr,
		Protocol:         "graphql",
		Codec:            "json",
		RequestEncoding:  "identity",
		ResponseEncoding: "identity",
	}
	for key, vals := range ex.httpReq.Header {
		info.RequestHeader().SetValues(key, append([]string(nil), vals...))
	}
	stream := &rpcServerStream{request: req}
	if err := ex.c.server.Call(ex.httpReq.Context(), proc, info, stream); err != nil {
		return nil, connectErrorToFieldError(err)
	}
	if !stream.sent || stream.response == nil {
		return nil, &fieldError{message: fmt.Sprintf("RPC %s returned no response message", proc)}
	}
	return stream.response, nil
}

func connectErrorToFieldError(err error) *fieldError {
	var ce *connect.Error
	if errors.As(err, &ce) && ce != nil {
		name := ce.Code().String()
		return &fieldError{
			message:    ce.Message(),
			extensions: map[string]any{"code": strings.ToUpper(name)},
		}
	}
	name := connect.CodeOf(err).String()
	return &fieldError{
		message:    name,
		extensions: map[string]any{"code": strings.ToUpper(name)},
	}
}
