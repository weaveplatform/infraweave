package deployment

// TestBinaryFIPSFile is the file in a capability profile's evidence
// directory in which the acceptance suite's test binary records the FIPS
// 140-3 mode it runs in and the Go Cryptographic Module it was built
// with; a --fips cloud run holds every deployed process to that module.
const TestBinaryFIPSFile = "fips-test-binary.json"

// TestBinaryFIPS is TestBinaryFIPSFile's content: the mode as off, on or
// only, and the module's version as crypto/fips140.Version reports it,
// which is latest for a binary built without a frozen module.
type TestBinaryFIPS struct {
	Mode   string `json:"mode"`
	Module string `json:"module"`
}
