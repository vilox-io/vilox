package harmony

import "testing"

func TestArkWebForwardInventoryDoesNotRemoveReverseOrChangedOwner(t *testing.T) {
	if found, err := harmonyForwardPresent([]byte("phone tcp:12345 tcp:9222 [Forward]\n"), "phone", "tcp:12345", "tcp:9222"); err != nil || !found {
		t.Fatal(found, err)
	}
	if found, err := harmonyForwardPresent([]byte("phone tcp:12345 tcp:9222 [Reverse]\n"), "phone", "tcp:12345", "tcp:9222"); err != nil || found {
		t.Fatal(found, err)
	}
	for _, raw := range []string{"another-phone tcp:12345 tcp:9222 [Forward]\n", "phone tcp:12345 tcp:9333 [Forward]\n", "", "phone tcp:12345 tcp:9222 [Unconfirmed]\n"} {
		if _, err := harmonyForwardPresent([]byte(raw), "phone", "tcp:12345", "tcp:9222"); err == nil {
			t.Fatalf("unowned/incomplete mapping accepted: %q", raw)
		}
	}
	if found, err := harmonyForwardPresent([]byte("[Empty]"), "phone", "tcp:12345", "tcp:9222"); err != nil || found {
		t.Fatal(found, err)
	}
}

func TestArkWebKernelUIDMustMatchExactBundleManagerIdentity(t *testing.T) {
	valid := []byte("dev.vilox.demo:\n{\"applicationInfo\":{\"name\":\"dev.vilox.demo\",\"bundleName\":\"dev.vilox.demo\",\"uid\":20010001}}")
	if uid, err := harmonyBundleUID(valid, "dev.vilox.demo"); err != nil || uid != "20010001" {
		t.Fatal(uid, err)
	}
	for _, raw := range []string{`{"applicationInfo":{"name":"other.app","uid":20010001}}`, `{"applicationInfo":{"name":"dev.vilox.demo","uid":0}}`, `{"applicationInfo":{"name":"dev.vilox.demo"}}`, `{"applicationInfo":{"name":"dev.vilox.demo","uid":20010001,"uid":20010002}}`} {
		if _, err := harmonyBundleUID([]byte(raw), "dev.vilox.demo"); err == nil {
			t.Fatalf("unconfirmed bundle UID accepted: %s", raw)
		}
	}
}
