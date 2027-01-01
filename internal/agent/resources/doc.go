// Package resources reads what the launcher's host uses of its CPUs, memory
// and disk, for the poll to report.
//
// ref: decision 0008 § "The worker API"
//
// # Input and output
//
// Input is the directory whose file system counts as the disk, the launcher's
// cache directory. Output is one wire.Resources for each read, or nil on an
// operating system other than Linux. Where the launcher's cgroup (version 2)
// limits the CPU or the memory, that figure is the group's use of its limit;
// otherwise it is the host's, from /proc. The CPU figure is the share used
// since the previous read.
//
// # Dependencies
//
// internal/agent/wire for the reported shape, and the kernel's /proc and
// cgroup files. internal/agent/cli gives the launcher one.
package resources
