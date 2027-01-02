// Package stacks constructs the stacks domain over its Deps. Stacks is
// the stacksapi.Stacks that the domains above it call, and Deletes the
// stacksapi.StackDeletes a scheduled delete deletes a stack through; SpaceGuard is the
// accessapi.SpaceGuard internal/app registers with the access domain, so
// a space a stack lives in cannot be deleted; PoolGuard is the
// workersapi.PoolGuard it registers with the workers domain, so a pool a
// stack names cannot be deleted, nor moved out of the stack's reach;
// GuardStacks registers
// another domain's stacksapi.StackGuard, which a stack's move and delete
// ask; BindConfiguration binds the configuration domain's
// stacksapi.StackConfiguration, the back edge the stack view reads a
// stack's contexts and config elements through; BindCloudAttachments binds
// the cloud domain's stacksapi.StackCloudAttachments, the back edge it
// reads a stack's AWS and Azure integration attachments through, and
// BindCredentials its stacksapi.StackCredentials, the back edge it reads
// the computed cloud credential variables of a stack's runtimeConfig
// through; SetStackStatus binds the
// runs domain's stacksapi.StackStatus, the back edge it reads each
// stack's blocker through; BindSources binds the vcs domain's
// stacksapi.StackSources, which a stack's sync and set of its tracked
// commit resolve refs through; BindIntegrations binds its
// stacksapi.StackIntegrations, which checks the integration a stack's
// write names; BindDestroyer binds the runs domain's
// stacksapi.StackDestroyer, which a delete with destroyResources creates
// its destroy run through; BindManagedState binds the state domain's
// stacksapi.ManagedState, which a stack's creation opens its default
// workspace through when infraweave keeps its state; BindStateRollbacks
// binds its stacksapi.StateRollbacks, which the stack view reads
// isStateRollback through; BindSchedules binds the schedules domain's
// stacksapi.StackSchedules, which the stack view reads its scheduled
// runs, tasks and deletes through; BindNotificationCounts binds the events
// domain's count of each stack's open notifications, and
// BindEventIntegrations its stacksapi.EventIntegrations, which the stack view
// reads its webhooks and chat channels through; SpaceOf is the accessapi.SpaceOf internal/app
// registers
// for the entity "stack", so the
// access domain decides a stack's operations in the stack's space, and
// BindingSpaceOf the one it registers for "stack_role_binding", so a
// stack binding's operations are decided in its stack's space too; Deps
// carry the access domain's accessapi.Bindings, through which the domain
// binds its stacks and removes a deleted stack's bindings, and
// accessapi.Grants, which explains the stacks a space's grants reach,
// and the workers domain's workersapi.Pools, which holds the pool a
// stack's write names, and the vendors domain's vendorsapi.Catalog, which
// a Terragrunt stack's effective versions are read from;
// RegisterEvents registers stacksapi.Changed with the outbox; API is its
// partial of the API's strict server, aliased StacksAPI; Purge deletes a
// deleted account's stacks PurgeBatch at a time, which internal/app runs
// for each accessapi.Deleted, and Held declares the columns that hold the
// access domain's accounts and spaces and the workers domain's pools, and
// Keys the stacks' key that
// other domains' columns hold, for the nightly orphan count;
// Stream is its migration stream, which internal/app registers after
// access'. Dependencies is the stacksapi.StackDependencies the domains
// that gate and feed runs read the graph through; Surfaces lists the
// expression surface of a dependency reference, and BindExpressions binds
// the registry that checks a reference's expression; DependencySpaceOf
// and ReferenceSpaceOf are the accessapi.SpaceOf internal/app registers
// for the entities "stack_dependency" and "stack_dependency_reference".
//
// # Input and output
//
// None of its own: the domain reaches PostgreSQL and the outbox through
// Deps.
//
// # Dependencies
//
// It imports accessapi, stacksapi, vendorsapi, workersapi, the domain's
// core, dependency, http and postgres packages, internal/kernel, platform/expr,
// platform/outbox,
// platform/sql/integrity and platform/sql/migrate. Only internal/app and
// cmd/ import it, as the constructors rule enforces.
package stacks
