package unity

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"strings"
	"testing"
)

func TestBundle(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if _, err := s.Bundle(); err == nil {
		t.Fatal("a bundle without a licence")
	}
	files := map[string][]byte{
		".config/unity3d/Unity/licenses/UnityEntitlementLicense.xml":           []byte("<xml>entitlement</xml>"),
		".config/unity3d/Unity/licenses/packages/packageAccessControlList.xml": []byte("<acl/>"),
	}
	if err := s.Save(files); err != nil {
		t.Fatal(err)
	}
	b, err := s.Bundle()
	if err != nil || !strings.HasPrefix(b, BundlePrefix) || strings.ContainsAny(b, "\n ") {
		t.Fatalf("%q %v", b, err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(b, BundlePrefix))
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	got := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		c, _ := io.ReadAll(tr)
		got[h.Name] = string(c)
	}
	for n, c := range files {
		if got[n] != string(c) {
			t.Errorf("%s: %q", n, got[n])
		}
	}
	// A licence file on its own is given as it is.
	if err := s.Save(map[string][]byte{LicenceFile: []byte("<License>x</License>")}); err != nil {
		t.Fatal(err)
	}
	if b, err := s.Bundle(); err != nil || b != "<License>x</License>" {
		t.Fatalf("%q %v", b, err)
	}
}
