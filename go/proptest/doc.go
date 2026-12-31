// Package proptest checks the Go implementation against generated input.
//
// A case consists of an annotated proto service, the responses of its RPCs, and
// a GraphQL query. The service goes through the real translation and mount, and
// the runtime's response is compared with the one computed by a reference
// executor that resolves one object at a time, without batching, concurrency,
// or pruning. The RPCs run in virtual time, which shows whether the runtime
// calls them concurrently and whether the order in which they return matters.
package proptest
