// Package filetoken seals and opens the tokens of the registry's signed
// file URLs: a token names one object of a store and the instant it
// expires, and carries an HMAC-SHA-256 under a key derived for the
// registry's file URLs alone, so a token of another surface, such as the
// state backend's, never opens here.
//
// ref: decision 0014 § "Signed file URLs"
//
// # Input and output
//
// None; it encodes and decodes tokens in memory, deriving their keys
// through Keys.
//
// # Dependencies
//
// It imports platform/objectstore for a store's name and the standard
// library's crypto. The protocol adapter seals and opens through it over
// the installation's crypt.Keyring.
package filetoken
