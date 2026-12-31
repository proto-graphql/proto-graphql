package graphqlconnect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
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

func (ex *executor) callProcedurePlan(proc string, spec connect.Spec, specOK bool, req proto.Message) (proto.Message, *fieldError) {
	if !specOK {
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
	info.RequestHeader().Set("Host", ex.httpReq.Host)
	ctx := ex.httpReq.Context()
	stream := &rpcServerStream{request: req}
	if err := ex.c.server.Call(ctx, proc, info, stream); err != nil {
		return nil, connectErrorToFieldError(ctx, err)
	}
	if !stream.sent || stream.response == nil {
		return nil, &fieldError{message: fmt.Sprintf("RPC %s returned no response message", proc)}
	}
	return stream.response, nil
}

func connectErrorToFieldError(ctx context.Context, err error) *fieldError {
	var ce *connect.Error
	if errors.As(err, &ce) && ce != nil {
		if !ce.IsRemote() {
			return fieldErrorFor(ce.Code(), ce.Message())
		}
		code := connect.CodeInternal
		if ctxErr := ctx.Err(); ctxErr != nil {
			code = contextErrorCode(ctxErr)
		}
		return fieldErrorFor(code, code.String())
	}
	code := contextErrorCode(err)
	return fieldErrorFor(code, code.String())
}

func fieldErrorFor(code connect.Code, message string) *fieldError {
	return &fieldError{
		message:    message,
		extensions: map[string]any{"code": strings.ToUpper(code.String())},
	}
}

func contextErrorCode(err error) connect.Code {
	switch {
	case errors.Is(err, context.Canceled):
		return connect.CodeCanceled
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return connect.CodeDeadlineExceeded
	default:
		return connect.CodeUnknown
	}
}

func (ex *executor) callProcedure(proc string, req proto.Message) (proto.Message, *fieldError) {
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
	info.RequestHeader().Set("Host", ex.httpReq.Host)
	ctx := ex.httpReq.Context()
	stream := &rpcServerStream{request: req}
	if err := ex.c.server.Call(ctx, proc, info, stream); err != nil {
		return nil, connectErrorToFieldError(ctx, err)
	}
	if !stream.sent || stream.response == nil {
		return nil, &fieldError{message: fmt.Sprintf("RPC %s returned no response message", proc)}
	}
	return stream.response, nil
}
