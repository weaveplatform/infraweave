package deps

import (
	"errors"
	"testing"
)

func TestUnitKubernetesAPIKubeconfigNamesTheHostEndpoint(t *testing.T) {
	got, err := serving([]byte("clusters:\n- cluster:\n    server: https://127.0.0.1:6443\n"), "https://127.0.0.1:32768")
	if err != nil || string(got) != "clusters:\n- cluster:\n    server: https://127.0.0.1:32768\n" {
		t.Fatalf("serving = %q, %v", got, err)
	}
	for _, config := range []string{
		"", "server: https://10.0.0.1:6443\n",
		"server: https://127.0.0.1:6443\nserver: https://127.0.0.1:6443\n",
	} {
		if _, err := serving([]byte(config), "https://127.0.0.1:1"); !errors.Is(err, ErrKubernetesAPI) {
			t.Errorf("serving(%q) = %v, want ErrKubernetesAPI", config, err)
		}
	}
}

func TestUnitKubernetesAPITerminateWithoutContainer(t *testing.T) {
	var none *KubernetesAPI
	if err := none.Terminate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := (&KubernetesAPI{}).Terminate(t.Context()); err != nil {
		t.Fatal(err)
	}
}
