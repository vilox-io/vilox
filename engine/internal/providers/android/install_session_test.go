package android

import "testing"

func TestSessionClosureRequiresExactFinalHistory(t *testing.T) {
	good := "Active install sessions:\n  \nHistorical install sessions:\n  Session 123:\n    mDestroyed=true mFinalStatus=1 mFinalMessage=null\n  Session 124:\n    mDestroyed=false mFinalStatus=0 mFinalMessage=null\n"
	if p, e := finalizedInstallSession(good, "123"); e != nil || p != "package-installer-final:123:1" {
		t.Fatal(p, e)
	}
	for _, id := range []string{"12", "124", "999"} {
		if _, e := finalizedInstallSession(good, id); e == nil {
			t.Fatal("absence or pending result treated as completion", id)
		}
	}
	activeOnly := "Active install sessions:\n  Session 123:\n    mDestroyed=true mFinalStatus=1 mFinalMessage=null\nHistorical install sessions:\n"
	if _, e := finalizedInstallSession(activeOnly, "123"); e == nil {
		t.Fatal("active session used as final history")
	}
	wrapped := "Historical install sessions:\n  Session 123:\n    mDestro\n  yed=true mFinalSta\n  tus=-115 mFinalMessage=abandoned\n"
	if _, e := finalizedInstallSession(wrapped, "123"); e != nil {
		t.Fatal(e)
	}
}
