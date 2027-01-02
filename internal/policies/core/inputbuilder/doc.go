// Package inputbuilder builds the input each policy type evaluates, from facts
// its caller read. Builder answers a document in the published contract's field
// models, which it validates against the contract's schema, and refuses facts
// that are missing, contradictory or of another type as policyapi.ErrInput.
//
// # Input and output
//
// None; it reads no database, recovers no secret value and encodes in memory.
//
// # Dependencies
//
// It imports internal/kernel, access/api, policies/api and
// policies/core/inputs.
package inputbuilder
