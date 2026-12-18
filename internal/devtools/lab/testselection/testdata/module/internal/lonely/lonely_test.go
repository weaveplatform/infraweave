package lonely

// source quotes test functions that the package does not declare.
const source = `
func TestAccFeatures(t *testing.T) {}
func TestUnitLonely(t *testing.T) {}
func TestE2ELonely(t *testing.T) {}
`

type quoted struct{}

func (quoted) TestUnitMethod() string { return source }
