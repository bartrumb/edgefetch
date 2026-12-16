package main

import "testing"

func TestAllowPrivateNeverReachesCloudMetadata(t *testing.T) {
	ctrl := newAgentPrivateControl(nil)
	for _, a := range []string{"169.254.169.254:80", "169.254.170.2:80", "[::ffff:169.254.169.254]:80", "[fd00:ec2::254]:80", "[fd20:ce::254]:80", "100.100.100.200:80", "168.63.129.16:80"} {
		if err := ctrl("tcp", a, nil); err == nil {
			t.Errorf("%s was allowed", a)
		}
	}
	for _, a := range []string{"192.168.1.10:80", "10.0.0.5:8123", "127.0.0.1:8080", "[fd00::5]:80", "100.64.0.7:80", "93.184.216.34:443"} {
		if err := ctrl("tcp", a, nil); err != nil {
			t.Errorf("%s was refused: %v", a, err)
		}
	}
}
