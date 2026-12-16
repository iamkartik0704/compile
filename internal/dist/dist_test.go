package dist

import "testing"

func TestSelectLinuxReleaseAsset(t *testing.T) {
	tests := []struct {
		name   string
		assets []releaseAsset
		want   string
	}{
		{
			name: "prefers deb and ignores Windows installer",
			assets: []releaseAsset{
				{Name: "compile-setup.exe", BrowserDownloadURL: "https://example.com/windows.exe"},
				{Name: "compile-linux-amd64-2.0.0.tar.gz", BrowserDownloadURL: "https://example.com/linux.tar.gz"},
				{Name: "compile-linux-amd64-2.0.0.deb", BrowserDownloadURL: "https://example.com/linux.deb"},
			},
			want: "https://example.com/linux.deb",
		},
		{
			name: "falls back to Linux tarball",
			assets: []releaseAsset{
				{Name: "compile-setup.exe", BrowserDownloadURL: "https://example.com/windows.exe"},
				{Name: "compile-linux-amd64-2.0.0.tar.gz", BrowserDownloadURL: "https://example.com/linux.tar.gz"},
			},
			want: "https://example.com/linux.tar.gz",
		},
		{
			name: "no Linux assets",
			assets: []releaseAsset{
				{Name: "compile-setup.exe", BrowserDownloadURL: "https://example.com/windows.exe"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := selectLinuxReleaseAsset(tt.assets); got != tt.want {
				t.Errorf("selectLinuxReleaseAsset() = %q, want %q", got, tt.want)
			}
		})
	}
}
