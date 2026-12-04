// Package vcsci coordinates selection and reporting for the VCS workflow.
//
// # Input and output
//
// It reads the workflow event, checkout and run results. It writes the provider
// matrix, a job summary, failure issues and the nightly coverage baseline.
//
// # Dependencies
//
// It uses Git, Go, the lab's suite catalogue and GitHub Actions services.
package vcsci
