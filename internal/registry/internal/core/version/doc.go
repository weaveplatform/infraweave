// Package version is the registry's module version logic: a version's
// number and the rule that frees it, its states, its creation from a
// commit of the module's repository, the job that builds its archive
// once into the modules object store and describes its source, and the
// reads and curating writes of a module's versions.
//
// # Input and output
//
// Parse takes a number as a caller writes it and answers its normalized
// Number, or ErrFormat or ErrBuildMetadata in Spacelift's words. Free
// takes the versions of a module that hold numbers and a Number and
// answers nil or the *InUseError of the version that holds it.
// Describe takes a module's source as an fs.FS and the module's name and
// answers its Metadata: the root, each directory under modules and under
// examples. Service.CreateVersion takes a registryapi.NewVersion and
// answers a PENDING Version, or a *kernel.Invalid for a held or malformed
// number, an unknown commit or an unreadable configuration file.
// Service.Archive is the handler of ArchiveKind: it makes a version
// ACTIVE, with its Metadata, once its archive is committed, or FAILED
// when the archive cannot be built. FindVersion, CountVersions, Search,
// Suggest, Current and Latest read a module's versions; Annotate, Yank
// and Delete answer the Version they wrote, or ErrNotFound; Delete and
// DeleteArchives delete archives in the caller's transaction.
//
// # Dependencies
//
// It imports internal/kernel, internal/kernel/search,
// internal/platform/{objectstore,queue,tx}, the registry's api, port and
// testcase packages, the runs domain's api for the configuration file's
// path, and HashiCorp's terraform-config-inspect and hcl to read a
// module's source. Its Store, Objects and Jobs are the registry's pg
// adapter, blobs.Objects and queue.Queue.
package version
