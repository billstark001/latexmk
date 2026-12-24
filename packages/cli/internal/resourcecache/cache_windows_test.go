package resourcecache

import "testing"

func TestProjectOutsideCacheWindowsVolumes(t *testing.T) {
	for _, tc := range []struct {
		name, cache, project string
		allowed              bool
	}{
		{"different drives", `C:\cache`, `D:\cache\paper`, true},
		{"same drive ignoring case", `C:\cache`, `c:\cache\paper`, false},
		{"cache inside project", `D:\paper\cache`, `D:\paper`, true},
		{"different shares", `\\host\one\cache`, `\\host\two\cache\paper`, true},
		{"same share ignoring case", `\\host\one\cache`, `\\HOST\ONE\cache\paper`, false},
		{"drive and share", `C:\cache`, `\\host\one\paper`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkProjectOutsideCache(tc.cache, tc.project)
			if (err == nil) != tc.allowed {
				t.Fatalf("cache %q, project %q: allowed = %t, error = %v", tc.cache, tc.project, tc.allowed, err)
			}
		})
	}
}
