package k8spin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const helmGoMod = "module helm.sh/helm/v4\n\ngo 1.25\n\nrequire (\n\tk8s.io/client-go v0.37.2\n\tk8s.io/api v0.37.2\n)\n"

func TestUnitPinsHoldK8sModulesAtHelmMinor(t *testing.T) {
	repo := "module example.com/m\n\ngo 1.25\n\nrequire (\n" +
		"\tk8s.io/client-go v0.38.0\n\tk8s.io/api v0.38.0\n\tk8s.io/streaming v0.38.0\n" +
		"\tk8s.io/kube-openapi v0.0.0-20261014044854-ca3452a79603\n\tk8s.io/klog/v2 v2.140.0\n\tgithub.com/x/y v0.38.0\n)\n"

	pins, err := Pins([]byte(repo), []byte(helmGoMod))

	require.NoError(t, err)
	assert.Equal(t, []string{"k8s.io/client-go@v0.37", "k8s.io/api@v0.37", "k8s.io/streaming@v0.37"}, pins)
}

func TestUnitPinsRefuseGoModWithoutClientGo(t *testing.T) {
	_, err := Pins([]byte("module m\n"), []byte("module helm.sh/helm/v4\n"))

	assert.ErrorContains(t, err, "does not require k8s.io/client-go")
}

func TestUnitPinsRefuseUnparsableGoMod(t *testing.T) {
	_, err := Pins([]byte("module m\n"), []byte("require ("))
	assert.ErrorContains(t, err, "parse helm go.mod")

	_, err = Pins([]byte("require ("), []byte(helmGoMod))
	assert.ErrorContains(t, err, "parse go.mod")
}
