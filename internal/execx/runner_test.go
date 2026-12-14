package execx

import (
	"reflect"
	"testing"
)

func TestEnvironWithout(t *testing.T) {
	env := []string{"PATH=/bin", "REX_BLOCK=block:1", "REX_BLOCKS=keep", "HOME=/h"}
	got := environWithout(env, []string{"REX_BLOCK"})
	want := []string{"PATH=/bin", "REX_BLOCKS=keep", "HOME=/h"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
}
