package proptest

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
	"pgregory.net/rapid"

	"github.com/proto-graphql/proto-graphql/go/internal/ir"
)

// backend implements the RPCs of a generated service. The reference executor
// runs first and draws an answer for every call it needs; the Connect server
// then replays those answers to the runtime.
type backend struct {
	t       *rapid.T
	service protoreflect.ServiceDescriptor
	batches map[string]*ir.Batch // by procedure

	answers map[string]*answer
	order   []string

	// delay returns how long an RPC takes.
	delay func(receivedCall) time.Duration

	mu       sync.Mutex
	received []receivedCall
}

// receivedCall is a call from the runtime.
type receivedCall struct {
	procedure string
	message   string // callKey of the whole request
	// requests holds the callKey of a request for each key of a batch call, or
	// of the whole request for other calls.
	requests []string
}

// answer is the result of a unary call, or of a batch call for a single key. A
// batch call answers each key independently of the other keys in the request,
// so the way the runtime groups keys must not affect the response.
type answer struct {
	code     connect.Code // 0 when the call succeeds
	message  string       // error message, distinct for each failure
	response protoreflect.Message
	entities []protoreflect.Message
}

func newBackend(t *rapid.T, service protoreflect.ServiceDescriptor, doc *ir.Subgraph) *backend {
	b := &backend{
		t:       t,
		service: service,
		batches: map[string]*ir.Batch{},
		answers: map[string]*answer{},
	}
	for _, o := range doc.Objects {
		if r := o.EntityResolver; r != nil && r.Batch != nil {
			b.batches[r.Procedure] = r.Batch
		}
		for _, f := range o.Fields {
			if r := f.Source.RPC; r != nil && r.Batch != nil {
				b.batches[r.Procedure] = r.Batch
			}
		}
	}
	return b
}

func (b *backend) method(procedure string) protoreflect.MethodDescriptor {
	return b.service.Methods().ByName(protoreflect.Name(procedure[strings.LastIndexByte(procedure, '/')+1:]))
}

func callKey(procedure string, request protoreflect.Message) string {
	text, err := proto.MarshalOptions{Deterministic: true}.Marshal(request.Interface())
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%s %x", procedure, text)
}

func (b *backend) store(key string, a *answer) *answer {
	if a.code != 0 {
		a.message = "failure of " + key
	}
	b.answers[key] = a
	b.order = append(b.order, key)
	return a
}

// unary returns the answer of a call that is not batched, drawing it on first
// use.
func (b *backend) unary(procedure string, request protoreflect.Message) *answer {
	key := callKey(procedure, request)
	if a := b.answers[key]; a != nil {
		return a
	}
	return b.store(key, rapid.Custom(func(t *rapid.T) *answer {
		if code := drawFailure(t); code != 0 {
			return &answer{code: code}
		}
		return &answer{response: drawMessage(t, b.method(procedure).Output(), maxMessageDepth)}
	}).Draw(b.t, "answer"))
}

// batchKey returns the answer of a batch call for the only key in request.
func (b *backend) batchKey(procedure string, request protoreflect.Message) *answer {
	batch := b.batches[procedure]
	keys := request.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(batch.KeyField))
	// A failure is shared by every key because the runtime may put any of them
	// in the same request.
	shared := callKey(procedure, withoutField(request, keys))
	failure := b.answers[shared]
	if failure == nil {
		failure = b.store(shared, &answer{code: drawFailure(b.t)})
	}
	if failure.code != 0 {
		return failure
	}
	key := callKey(procedure, request)
	if a := b.answers[key]; a != nil {
		return a
	}
	entity := b.method(procedure).Output().Fields().ByNumber(protoreflect.FieldNumber(batch.EntityField)).Message()
	entityKey := entity.Fields().ByNumber(protoreflect.FieldNumber(batch.EntityKey))
	minimum, maximum := 1, 1
	switch {
	case batch.Group:
		minimum, maximum = 0, 3
	case oneIn(b.t, 6, "missing"):
		minimum, maximum = 0, 0
	case oneIn(b.t, 8, "duplicate"):
		minimum, maximum = 2, 2
	}
	a := &answer{entities: rapid.SliceOfN(rapid.Custom(func(t *rapid.T) protoreflect.Message {
		return drawMessage(t, entity, maxMessageDepth)
	}), minimum, maximum).Draw(b.t, "entities")}
	for _, m := range a.entities {
		m.Set(entityKey, request.Get(keys).List().Get(0))
	}
	return b.store(key, a)
}

func withoutField(m protoreflect.Message, fd protoreflect.FieldDescriptor) protoreflect.Message {
	rest := proto.Clone(m.Interface()).ProtoReflect()
	rest.Clear(fd)
	return rest
}

func drawFailure(t *rapid.T) connect.Code {
	if !oneIn(t, 12, "fails") {
		return 0
	}
	return rapid.SampledFrom([]connect.Code{connect.CodeUnavailable, connect.CodeNotFound}).Draw(t, "code")
}

const maxMessageDepth = 3

// drawMessage draws a message whose nested messages are at most depth levels
// deep.
func drawMessage(t *rapid.T, md protoreflect.MessageDescriptor, depth int) protoreflect.Message {
	m := dynamicpb.NewMessage(md)
	for i := range md.Fields().Len() {
		fd := md.Fields().Get(i)
		if oneof := fd.ContainingOneof(); oneof != nil && !oneof.IsSynthetic() {
			if oneof.Fields().Get(0) != fd {
				continue
			}
			// The draw comes before the depth check because rapid requires every
			// custom generator to draw something.
			if unset := oneIn(t, 5, "unset"); !unset && depth > 0 {
				member := oneof.Fields().Get(rapid.IntRange(0, oneof.Fields().Len()-1).Draw(t, "member"))
				m.Set(member, drawValue(t, member, depth))
			}
			continue
		}
		if fd.Message() != nil && !isWellKnown(fd.Message()) && depth == 0 {
			continue
		}
		if fd.IsList() {
			for _, v := range rapid.SliceOfN(rapid.Custom(func(t *rapid.T) protoreflect.Value {
				return drawValue(t, fd, depth)
			}), 0, 3).Draw(t, "list") {
				m.Mutable(fd).List().Append(v)
			}
			continue
		}
		if fd.HasPresence() && oneIn(t, 5, "unset") {
			continue
		}
		m.Set(fd, drawValue(t, fd, depth))
	}
	return m
}

func isWellKnown(md protoreflect.MessageDescriptor) bool {
	return md.ParentFile().Package() == "google.protobuf"
}

// drawValue draws from small sets so that keys repeat across objects, and
// includes values that the GraphQL type of the field cannot represent.
func drawValue(t *rapid.T, fd protoreflect.FieldDescriptor, depth int) protoreflect.Value {
	switch fd.Kind() {
	case protoreflect.StringKind:
		return sample(t, "a", "b", "c", "")
	case protoreflect.BoolKind:
		return sample(t, false, true)
	case protoreflect.BytesKind:
		return sample(t, []byte{}, []byte{0}, []byte{0xfb, 0xff})
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return sample[int32](t, 1, 2, 0, -1, math.MaxInt32, math.MinInt32)
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return sample[int64](t, 1, 2, 0, -1, math.MaxInt64, math.MinInt64)
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return sample[uint32](t, 1, 2, 0, 1, 2, math.MaxInt32, math.MaxUint32)
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return sample[uint64](t, 1, 2, 0, math.MaxUint64)
	case protoreflect.FloatKind:
		return sample[float32](t, 1, 0.1, 0, 1e21, -2.5, float32(math.NaN()))
	case protoreflect.DoubleKind:
		return sample[float64](t, 1, 0.1, 0, 1e21, 1e-7, math.Inf(1))
	case protoreflect.EnumKind:
		return sample[protoreflect.EnumNumber](t, 1, 0, 1, 2, 0, 9)
	case protoreflect.MessageKind:
		return protoreflect.ValueOf(drawMessage(t, fd.Message(), depth-1))
	default:
		panic(fmt.Sprintf("unsupported kind %s", fd.Kind()))
	}
}

func sample[E any](t *rapid.T, values ...E) protoreflect.Value {
	return protoreflect.ValueOf(rapid.SampledFrom(values).Draw(t, "value"))
}

// takeCalls returns the calls since the last takeCalls, in an order that does
// not depend on when they arrived.
func (b *backend) takeCalls() []receivedCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	calls := b.received
	b.received = nil
	slices.SortFunc(calls, func(x, y receivedCall) int { return strings.Compare(x.message, y.message) })
	return calls
}

// drawDelay draws a duration for every answer, so that the RPCs of a query
// return in a random but reproducible order.
func (b *backend) drawDelay(t *rapid.T) func(receivedCall) time.Duration {
	seconds := rapid.SliceOfN(rapid.IntRange(1, 4), 8, 8).Draw(t, "seconds")
	delays := map[string]time.Duration{}
	for i, key := range b.order {
		// The milliseconds keep RPCs that start together from returning together.
		delays[key] = time.Duration(seconds[i%len(seconds)])*time.Second + time.Duration(i)*time.Millisecond
	}
	return func(c receivedCall) time.Duration {
		if len(c.requests) == 0 {
			return 0
		}
		return delays[c.requests[0]]
	}
}

// server returns a Connect server that replays the drawn answers.
func (b *backend) server() *connect.Server {
	server := connect.NewServer()
	for i := range b.service.Methods().Len() {
		md := b.service.Methods().Get(i)
		procedure := fmt.Sprintf("/%s/%s", b.service.FullName(), md.Name())
		server.Register(connect.Method{
			Spec: connect.Spec{Procedure: procedure, Schema: md, StreamType: connect.StreamTypeUnary},
			Handler: func(_ context.Context, _ connect.Spec, stream connect.ServerStream) error {
				request := dynamicpb.NewMessage(md.Input())
				if err := stream.Receive(request); err != nil {
					return err
				}
				response, err := b.replay(procedure, md, request)
				if err != nil {
					return err
				}
				return stream.Send(response.Interface())
			},
		})
	}
	return server
}

func (b *backend) replay(procedure string, md protoreflect.MethodDescriptor, request protoreflect.Message) (protoreflect.Message, error) {
	c := receivedCall{procedure: procedure, message: callKey(procedure, request)}
	batch := b.batches[procedure]
	var rest protoreflect.Message
	if batch == nil {
		c.requests = []string{c.message}
	} else {
		keyField := request.Descriptor().Fields().ByNumber(protoreflect.FieldNumber(batch.KeyField))
		rest = withoutField(request, keyField)
		keys := request.Get(keyField).List()
		for i := range keys.Len() {
			single := proto.Clone(rest.Interface()).ProtoReflect()
			single.Mutable(keyField).List().Append(keys.Get(i))
			c.requests = append(c.requests, callKey(procedure, single))
		}
	}
	b.mu.Lock()
	b.received = append(b.received, c)
	b.mu.Unlock()
	time.Sleep(b.delay(c))

	if batch == nil {
		a := b.lookUp(c.message)
		return a.response, a.err()
	}
	if a := b.lookUp(callKey(procedure, rest)); a.code != 0 {
		return nil, a.err()
	}
	response := dynamicpb.NewMessage(md.Output())
	entities := response.Mutable(md.Output().Fields().ByNumber(protoreflect.FieldNumber(batch.EntityField))).List()
	// Entities are matched by key, so they are returned in an order that
	// differs from the request.
	for _, request := range slices.Backward(c.requests) {
		a := b.lookUp(request)
		if a.code != 0 {
			return nil, a.err()
		}
		for _, entity := range a.entities {
			entities.Append(protoreflect.ValueOfMessage(entity))
		}
	}
	return response, nil
}

// lookUp returns the drawn answer, or an error for a call that the reference
// does not make.
func (b *backend) lookUp(key string) *answer {
	if a := b.answers[key]; a != nil {
		return a
	}
	return &answer{code: connect.CodeInternal, message: "unexpected call " + key}
}

func (a *answer) err() error {
	if a.code == 0 {
		return nil
	}
	return connect.NewError(a.code, a.message)
}

// GoString keeps the draw log of a failing case readable. The failure message
// contains the answers.
func (a *answer) GoString() string { return "answer" }

// String lists the drawn answers for a failure report.
func (b *backend) String() string {
	var out strings.Builder
	for _, key := range b.order {
		a := b.answers[key]
		fmt.Fprintf(&out, "%s ->", key)
		if a.code != 0 {
			fmt.Fprintf(&out, " error %s", a.code)
		}
		if a.response != nil {
			fmt.Fprintf(&out, " {%s}", prototext.MarshalOptions{}.Format(a.response.Interface()))
		}
		for _, entity := range a.entities {
			fmt.Fprintf(&out, " {%s}", prototext.MarshalOptions{}.Format(entity.Interface()))
		}
		out.WriteByte('\n')
	}
	return out.String()
}
