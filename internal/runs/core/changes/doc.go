// Package changes reads the changes a run's phases made, which the
// runChangesV2 and runChangesV3 operations answer. A run's worker uploads
// changes.json after planning, sealed with the run's artifact key; the
// service opens the one the run recorded last while planning, which
// blob_objects unseals, and decodes it with internal/iac/plan. A drift
// detection run's plan records its changes in the DRIFT phase, with the
// plan's own change types, and any other run's in the PLAN phase; an
// apply records none. A query that names no phase answers the phase the
// run recorded. A run that has not planned has no changes; one whose document
// retention removed answers ErrExpired. Each Set with changes carries
// when drift was first detected on each address of the run's stack that
// is marked drifted, for the entity's drifted time.
//
// Service.Resources serves Terraform and OpenTofu stacks alone, refusing
// another vendor's run as a *kernel.Invalid; Service.Entities serves
// every stack.
//
// Service.Card and Service.ChangedResources are what a chat message shows of
// a run: they take no caller and list addresses only.
//
// ref: decision 0008 § "Phases, reports and the plan decision"
// ref: decision 0013 § "Sealed objects"
//
// # Input and output
//
// New takes the Store, the Objects of blob_objects and the stacks
// domain's settings. Both reads answer read.ErrNotFound for a run the
// caller's account lacks, and the decoder's error for a document it
// refuses. Nothing is logged.
//
// # Dependencies
//
// It imports internal/iac and its plan, internal/kernel,
// platform/objectstore, runsapi, stacksapi and the domain's lifecycle and
// read packages. The domain's root constructs it over the postgres adapter.
package changes
