package browser

import "testing"

func TestParseLinuxBrowserConfinement(t *testing.T) {
	cases := []struct {
		name       string
		apparmor   string
		procAttr   string
		procStatus string
		want       string
	}{
		{
			name:       "apparmor edgefetch + seccomp filter",
			apparmor:   "edgefetch (enforce)\n",
			procStatus: "Name:\tedgefetch\nSeccomp:\t2\n",
			want:       "apparmor:edgefetch+seccomp+loopback-proxy",
		},
		{
			name:       "docker-default via legacy /proc/self/attr/current + seccomp",
			procAttr:   "docker-default (enforce)\n",
			procStatus: "Seccomp:\t2\n",
			want:       "apparmor:docker-default+seccomp+loopback-proxy",
		},
		{
			name:       "selinux container_t + seccomp",
			procAttr:   "system_u:system_r:container_t:s0:c123,c456\x00",
			procStatus: "Seccomp:\t2\n",
			want:       "selinux:container_t+seccomp+loopback-proxy",
		},
		{
			name:       "selinux spc_t unconfined + seccomp only",
			procAttr:   "system_u:system_r:spc_t:s0\x00",
			procStatus: "Seccomp:\t2\n",
			want:       "seccomp+loopback-proxy",
		},
		{
			name:       "unconfined host with no seccomp",
			apparmor:   "unconfined\n",
			procStatus: "Seccomp:\t0\n",
			want:       "unconfined+loopback-proxy",
		},
		{
			name:       "complain-only apparmor without seccomp",
			apparmor:   "edgefetch (complain)\n",
			procStatus: "Seccomp:\t0\n",
			want:       "mac-complain+loopback-proxy",
		},
		{
			name: "empty proc files",
			want: "unconfined+loopback-proxy",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseLinuxBrowserConfinement(tc.apparmor, tc.procAttr, tc.procStatus); got != tc.want {
				t.Fatalf("parseLinuxBrowserConfinement = %q, want %q", got, tc.want)
			}
		})
	}
}
