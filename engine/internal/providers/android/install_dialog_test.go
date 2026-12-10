package android

import "testing"

func TestInstallDialogFocused(t *testing.T) {
	tests := []struct {
		name string
		dump string
		want bool
	}{
		{
			name: "vivo intercept focused",
			dump: "mCurrentFocus=Window{9f4c3d2 u0 com.android.packageinstaller/com.android.packageinstaller.PackageInterceptActivity}",
			want: true,
		},
		{
			name: "aosp installer focused",
			dump: "mFocusedApp=AppWindowToken{abc token=Token{def ActivityRecord{123 u0 com.android.packageinstaller/com.android.packageinstaller.PackageInstallerActivity t42}}}",
			want: true,
		},
		{
			name: "vivo account verify",
			dump: "mCurrentFocus=Window{aaa u0 com.bbk.account/com.bbk.account.activity.AccountVerifyActivity}",
			want: true,
		},
		{
			name: "miui installer",
			dump: "mCurrentFocus=Window{bbb u0 com.miui.packageinstaller/com.miui.packageInstaller.ui.InstallerActivity}",
			want: true,
		},
		{
			name: "launcher focused",
			dump: "mCurrentFocus=Window{ccc u0 com.bbk.launcher2/com.bbk.launcher2.Launcher}",
			want: false,
		},
		{
			name: "settings focused",
			dump: "mCurrentFocus=Window{ddd u0 com.android.settings/com.android.settings.Settings$WifiSettingsActivity}",
			want: false,
		},
		{
			name: "unrelated installer mention",
			dump: "mSurface=Surface(name=com.android.packageinstaller)",
			want: false,
		},
		{
			name: "empty",
			dump: "",
			want: false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := installDialogFocused(test.dump); got != test.want {
				t.Fatalf("installDialogFocused(%q) = %v, want %v", test.dump, got, test.want)
			}
		})
	}
}

func TestInstallTapPoint(t *testing.T) {
	tests := []struct {
		name   string
		output string
		wantX  int
		wantY  int
		wantOK bool
	}{
		{name: "physical size vivo", output: "Physical size: 1080x2400", wantX: 540, wantY: 2232, wantOK: true},
		{name: "physical size small", output: "Physical size: 720x1600", wantX: 360, wantY: 1488, wantOK: true},
		{name: "bare size", output: "1080x2400", wantX: 540, wantY: 2232, wantOK: true},
		{name: "override wins", output: "Physical size: 1080x2400\nOverride size: 720x1600", wantX: 360, wantY: 1488, wantOK: true},
		{name: "trailing newline", output: "Physical size: 1080x2400\n", wantX: 540, wantY: 2232, wantOK: true},
		{name: "empty", output: "", wantOK: false},
		{name: "no dimensions", output: "Physical size:", wantOK: false},
		{name: "not numbers", output: "Physical size: axb", wantOK: false},
		{name: "zero width", output: "Physical size: 0x2400", wantOK: false},
		{name: "zero height", output: "Physical size: 1080x0", wantOK: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			x, y, ok := installTapPoint(test.output)
			if ok != test.wantOK {
				t.Fatalf("installTapPoint(%q) ok = %v, want %v", test.output, ok, test.wantOK)
			}
			if !ok {
				return
			}
			if x != test.wantX || y != test.wantY {
				t.Fatalf("installTapPoint(%q) = (%d, %d), want (%d, %d)", test.output, x, y, test.wantX, test.wantY)
			}
		})
	}
}
