// Package password hashes the passwords infraweave-lab's deployments sign in
// with: the break-glass credential of an organization, in the PBKDF2-SHA256
// format the access domain verifies, and a Dex static user's, in bcrypt.
// NewCommand serves Hash as infraweave-lab's password hash.
//
// # Input and output
//
// Hash reads the password as the first line of its reader, so it never
// appears in a process list, and writes the hash and a newline to its
// writer. The password is never written anywhere else, and no error
// carries it.
//
// # Dependencies
//
// cobra for the command, internal/app for the break-glass hash and
// x/crypto's bcrypt.
package password
