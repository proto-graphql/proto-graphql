// Package rpccall invokes registered Connect RPCs in process through
// connect.Server.Call.
package rpccall

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
)

type unaryStream struct {
	request  proto.Message
	received bool
	response proto.Message
	sent     bool
}

func (s *unaryStream) Receive(msg any) error {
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
	return proto.Unmarshal(b, target)
}

func (s *unaryStream) SendHeaders() error { return nil }

func (s *unaryStream) Send(msg any) error {
	if s.sent {
		return errors.New("unary RPC sent more than one response message")
	}
	p, ok := msg.(proto.Message)
	if !ok {
		return fmt.Errorf("expected proto.Message, got %T", msg)
	}
	s.response = proto.Clone(p)
	s.sent = true
	return nil
}

// Call invokes spec on server once and copies headers to the call info, as the
// GraphQL runtime does. The response message is cloned on Send.
func Call[T proto.Message](ctx context.Context, server *connect.Server, spec connect.Spec, req proto.Message, headers http.Header) (T, error) {
	var zero T
	info := &connect.CallInfo{
		Spec:             spec,
		Protocol:         "graphql",
		Codec:            "json",
		RequestEncoding:  "identity",
		ResponseEncoding: "identity",
	}
	for key, vals := range headers {
		info.RequestHeader().SetValues(key, append([]string(nil), vals...))
	}
	stream := &unaryStream{request: req}
	if err := server.Call(ctx, spec.Procedure, info, stream); err != nil {
		return zero, err
	}
	if !stream.sent || stream.response == nil {
		return zero, fmt.Errorf("RPC %s returned no response message", spec.Procedure)
	}
	resp, ok := stream.response.(T)
	if !ok {
		return zero, fmt.Errorf("RPC %s returned %T, want %T", spec.Procedure, stream.response, zero)
	}
	return resp, nil
}
