package main

import (
	"net/netip"
	"net/url"
	"testing"
)

func TestIMDSGuardRejectsMetadataHostsAndTransitionIPsUnderAllowPrivate(t *testing.T) {
	t.Parallel()

	blockedURLs := []string{
		"http://169.254.169.254/latest/meta-data/",
		"https://169.254.170.2/v2/credentials",
		"http://100.100.100.200/latest/meta-data/",
		"http://168.63.129.16/machine/?comp=goalstate",
		"http://[::ffff:169.254.169.254]/latest/meta-data/",
		"http://[64:ff9b::169.254.169.254]/latest/meta-data/",
		"http://[64:ff9b:1::169.254.169.254]/latest/meta-data/",
		"http://[2002:a9fe:a9fe::1]/latest/meta-data/",
		"http://[::169.254.169.254]/latest/meta-data/",
		"http://[::ffff:0:169.254.169.254]/latest/meta-data/",
		"http://[fd00:ec2::254]/latest/meta-data/",
		"http://[fd00:ec2::23]/",
		"http://[fd20:ce::254]/opc/v2/instance/",
		"http://[fe80::a9fe:a9fe]/latest/meta-data/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://v1.metadata.google.internal./computeMetadata/v1/",
		"http://metadata.goog/computeMetadata/v1/",
		"http://instance-data/latest/meta-data/",
		"http://instance-data.ec2.internal/latest/meta-data/",
		"http://metadata.tencentyun.com/latest/meta-data/",
		"http://metadata.azure.internal/metadata/instance",
		"http://2852039166/latest/meta-data/",
		"http://0xa9fea9fe/latest/meta-data/",
	}
	for _, raw := range blockedURLs {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if err := allowHTTPAndHTTPSNoUserInfo(u); err == nil {
			t.Errorf("allowHTTPAndHTTPSNoUserInfo(%q) = nil, want cloud metadata refusal", raw)
		}
	}

	// Private LAN addresses remain allowed under --allow-private.
	for _, raw := range []string{
		"http://192.168.1.20/status",
		"http://10.0.0.5:8080/api",
		"http://homeassistant.local:8123/",
		"https://example.com/",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if err := allowHTTPAndHTTPSNoUserInfo(u); err != nil {
			t.Errorf("allowHTTPAndHTTPSNoUserInfo(%q) = %v, want nil", raw, err)
		}
	}

	// Dial-time control under --allow-private refuses every IMDS IP including IPv6 transition prefixes.
	ctrl := egressTargetControl(true, nil)
	for _, addr := range []string{
		"169.254.169.254:80",
		"[::ffff:169.254.169.254]:80",
		"[64:ff9b::169.254.169.254]:80",
		"[64:ff9b:1::169.254.169.254]:80",
		"[2002:a9fe:a9fe::1]:80",
		"[::169.254.169.254]:80",
		"[::ffff:0:169.254.169.254]:80",
		"[fd00:ec2::254]:80",
		"[fd00:ec2::23]:80",
		"[fd20:ce::254]:80",
		"[fe80::a9fe:a9fe]:80",
		"100.100.100.200:80",
		"168.63.129.16:80",
	} {
		if err := ctrl("tcp", addr, nil); err == nil {
			t.Errorf("egressTargetControl(allowPrivate=true)(%q) = nil, want error", addr)
		}
	}
	if err := ctrl("tcp", "10.0.0.5:8080", nil); err != nil {
		t.Errorf("egressTargetControl(allowPrivate=true)(10.0.0.5:8080) = %v, want nil", err)
	}
	if !isCloudMetadataAddr(netip.MustParseAddr("2002:a9fe:a9fe::1")) {
		t.Error("isCloudMetadataAddr must catch 6to4-wrapped IMDS")
	}
}
