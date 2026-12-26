package localcert

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func expectedFingerprint(cert *x509.Certificate) string {
	digest := sha256.Sum256(cert.Raw)
	parts := make([]string, len(digest))
	for index, value := range digest {
		parts[index] = fmt.Sprintf("%02X", value)
	}
	return strings.Join(parts, ":")
}

func assertFileExists(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.IsDir() {
		t.Fatalf("%s is a directory", path)
	}
}

func TestEnsureGeneratesReusesAndForceReissuesLeaf(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDER_TLS_DIR", dir)

	first, err := Ensure(false, true)
	if err != nil {
		t.Fatalf("Ensure(first) error = %v", err)
	}
	if !first.Generated || first.Dir != dir {
		t.Fatalf("first set = %+v", first)
	}
	for _, path := range []string{first.CACert, first.CAKey, first.CACer, first.Cert, first.Key, first.Info} {
		assertFileExists(t, path)
		if filepath.Dir(path) != dir {
			t.Fatalf("certificate path %s is outside %s", path, dir)
		}
	}
	if len(first.DNS) == 0 || len(first.IPs) == 0 {
		t.Fatalf("empty SAN lists: dns=%v ips=%v", first.DNS, first.IPs)
	}
	if !slices.Contains(first.DNS, "localhost") || !slices.Contains(first.IPs, "127.0.0.1") || !slices.Contains(first.IPs, "::1") {
		t.Fatalf("default SANs missing: dns=%v ips=%v", first.DNS, first.IPs)
	}
	if !slices.IsSorted(first.DNS) || !slices.IsSorted(first.IPs) {
		t.Fatalf("SAN lists are not sorted: dns=%v ips=%v", first.DNS, first.IPs)
	}
	wantDNS, wantIPs, err := desiredNames()
	if err != nil {
		t.Fatalf("desiredNames(): %v", err)
	}
	if !slices.Equal(first.DNS, wantDNS) || !slices.Equal(first.IPs, wantIPs) {
		t.Fatalf("Set SAN mismatch: got dns=%v ips=%v, want dns=%v ips=%v", first.DNS, first.IPs, wantDNS, wantIPs)
	}

	caCert, err := readCertificatePEM(first.CACert)
	if err != nil {
		t.Fatalf("read CA: %v", err)
	}
	caKey, err := readRSAKeyPEM(first.CAKey)
	if err != nil {
		t.Fatalf("read CA key: %v", err)
	}
	leafCert, err := readCertificatePEM(first.Cert)
	if err != nil {
		t.Fatalf("read leaf: %v", err)
	}
	leafKey, err := readRSAKeyPEM(first.Key)
	if err != nil {
		t.Fatalf("read leaf key: %v", err)
	}
	if caCert.PublicKey.(*rsa.PublicKey).N.BitLen() != caKeyBits {
		t.Fatalf("CA key bits = %d, want %d", caCert.PublicKey.(*rsa.PublicKey).N.BitLen(), caKeyBits)
	}
	if leafCert.PublicKey.(*rsa.PublicKey).N.BitLen() != leafKeyBits {
		t.Fatalf("leaf key bits = %d, want %d", leafCert.PublicKey.(*rsa.PublicKey).N.BitLen(), leafKeyBits)
	}
	if !caCert.IsCA || !caCert.BasicConstraintsValid || caCert.KeyUsage&x509.KeyUsageCertSign == 0 {
		t.Fatalf("CA constraints = %+v", caCert)
	}
	if leafCert.IsCA || leafCert.KeyUsage&x509.KeyUsageDigitalSignature == 0 || leafCert.KeyUsage&x509.KeyUsageKeyEncipherment == 0 {
		t.Fatalf("leaf constraints = %+v", leafCert)
	}
	if len(leafCert.ExtKeyUsage) != 1 || leafCert.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Fatalf("leaf ExtKeyUsage = %v", leafCert.ExtKeyUsage)
	}
	if err := validateCA(caCert, caKey, time.Now()); err != nil {
		t.Fatalf("validateCA() = %v", err)
	}
	if err := validateLeaf(leafCert, leafKey, caCert, first.DNS, first.IPs, time.Now()); err != nil {
		t.Fatalf("validateLeaf() = %v", err)
	}
	if !slices.Equal(leafCert.DNSNames, first.DNS) {
		t.Fatalf("leaf DNS SAN = %v, want %v", leafCert.DNSNames, first.DNS)
	}
	leafIPs := make([]string, 0, len(leafCert.IPAddresses))
	for _, address := range leafCert.IPAddresses {
		leafIPs = append(leafIPs, address.String())
	}
	if !slices.Equal(leafIPs, first.IPs) {
		t.Fatalf("leaf IP SAN = %v, want %v", leafIPs, first.IPs)
	}
	der, err := os.ReadFile(first.CACer)
	if err != nil || !slices.Equal(der, caCert.Raw) {
		t.Fatalf("CA DER export mismatch: %v", err)
	}
	if first.CAFingerprint != expectedFingerprint(caCert) {
		t.Fatalf("CAFingerprint = %q, want %q", first.CAFingerprint, expectedFingerprint(caCert))
	}
	if first.LeafValidTo != leafCert.NotAfter.UTC().Format(certificateTimeLayout) {
		t.Fatalf("LeafValidTo = %q, want %q", first.LeafValidTo, leafCert.NotAfter.UTC().Format(certificateTimeLayout))
	}
	if _, err := time.Parse(certificateTimeLayout, first.LeafValidTo); err != nil {
		t.Fatalf("LeafValidTo is not UTC RFC3339 with milliseconds: %v", err)
	}

	infoBytes, err := os.ReadFile(first.Info)
	if err != nil {
		t.Fatal(err)
	}
	var info serverInfo
	if err := json.Unmarshal(infoBytes, &info); err != nil {
		t.Fatalf("server-info.json invalid: %v", err)
	}
	if !slices.Equal(info.DNS, first.DNS) || !slices.Equal(info.IPs, first.IPs) {
		t.Fatalf("server-info SAN mismatch: %+v", info)
	}
	if _, err := time.Parse(certificateTimeLayout, info.GeneratedAt); err != nil {
		t.Fatalf("server-info generatedAt is invalid: %v", err)
	}

	if runtime.GOOS != "windows" {
		for _, path := range []string{first.CAKey, first.Key} {
			stat, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if stat.Mode().Perm() != 0o600 {
				t.Fatalf("%s permissions = %o, want 600", path, stat.Mode().Perm())
			}
		}
	}

	// A second Ensure is a no-op and reports Generated=false.
	second, err := Ensure(false, true)
	if err != nil {
		t.Fatalf("Ensure(second) error = %v", err)
	}
	if second.Generated || second.CAFingerprint != first.CAFingerprint || second.LeafValidTo != first.LeafValidTo {
		t.Fatalf("second set = %+v, first = %+v", second, first)
	}

	// --force reissues the leaf while preserving the CA.
	third, err := Ensure(true, true)
	if err != nil {
		t.Fatalf("Ensure(force) error = %v", err)
	}
	if !third.Generated || third.CAFingerprint != first.CAFingerprint {
		t.Fatalf("forced renewal changed CA: first=%q third=%q", first.CAFingerprint, third.CAFingerprint)
	}
	thirdCA, err := readCertificatePEM(third.CACert)
	if err != nil {
		t.Fatal(err)
	}
	thirdLeaf, err := readCertificatePEM(third.Cert)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(thirdCA.Raw, caCert.Raw) {
		t.Fatal("forced renewal replaced the CA certificate")
	}
	if slices.Equal(thirdLeaf.Raw, leafCert.Raw) {
		t.Fatal("forced renewal did not issue a new leaf")
	}
	thirdLeafKey, err := readRSAKeyPEM(third.Key)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateLeaf(thirdLeaf, thirdLeafKey, thirdCA, third.DNS, third.IPs, time.Now()); err != nil {
		t.Fatalf("forced renewal leaf invalid: %v", err)
	}
}

func TestEnsureRenewsLeafButReusesCA(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDER_TLS_DIR", dir)
	first, err := Ensure(false, true)
	if err != nil {
		t.Fatal(err)
	}
	firstCA, err := readCertificatePEM(first.CACert)
	if err != nil {
		t.Fatal(err)
	}
	firstLeaf, err := readCertificatePEM(first.Cert)
	if err != nil {
		t.Fatal(err)
	}
	paths := pathsFor(dir)

	// Changing SAN metadata makes the set stale; the CA must be preserved.
	infoBytes, err := os.ReadFile(first.Info)
	if err != nil {
		t.Fatal(err)
	}
	var info serverInfo
	if err := json.Unmarshal(infoBytes, &info); err != nil {
		t.Fatal(err)
	}
	info.DNS = append(info.DNS, "stale.example.invalid")
	changedInfo, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first.Info, append(changedInfo, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	renewed, err := Ensure(false, true)
	if err != nil {
		t.Fatalf("Ensure(SAN change) error = %v", err)
	}
	if !renewed.Generated || renewed.CAFingerprint != first.CAFingerprint {
		t.Fatalf("SAN renewal: generated=%v fingerprint=%q want %q", renewed.Generated, renewed.CAFingerprint, first.CAFingerprint)
	}
	renewedCA, err := readCertificatePEM(renewed.CACert)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(renewedCA.Raw, firstCA.Raw) {
		t.Fatal("SAN renewal replaced the CA")
	}
	renewedLeaf, err := readCertificatePEM(renewed.Cert)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Equal(renewedLeaf.Raw, firstLeaf.Raw) {
		t.Fatal("SAN renewal did not re-sign the leaf")
	}
	if slices.Contains(renewedLeaf.DNSNames, "stale.example.invalid") {
		t.Fatalf("new leaf retained stale SAN: %v", renewedLeaf.DNSNames)
	}
	if err := validateLeaf(renewedLeaf, mustReadKey(t, renewed.Key), renewedCA, renewed.DNS, renewed.IPs, time.Now()); err != nil {
		t.Fatalf("SAN-renewed leaf invalid: %v", err)
	}

	// A damaged server private key is a mismatch and causes only leaf renewal.
	if err := os.WriteFile(paths.Key, []byte("not a private key"), 0o600); err != nil {
		t.Fatal(err)
	}
	rekeyed, err := Ensure(false, true)
	if err != nil {
		t.Fatalf("Ensure(key mismatch) error = %v", err)
	}
	if !rekeyed.Generated || rekeyed.CAFingerprint != first.CAFingerprint {
		t.Fatalf("key mismatch renewal = %+v", rekeyed)
	}
	keyedLeaf, err := readCertificatePEM(rekeyed.Cert)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateLeaf(keyedLeaf, mustReadKey(t, rekeyed.Key), renewedCA, rekeyed.DNS, rekeyed.IPs, time.Now()); err != nil {
		t.Fatalf("re-keyed leaf invalid: %v", err)
	}

	// At a simulated time six days before expiry, isCurrent must reject the leaf
	// so the next startup re-signs it.
	if isCurrent(paths, first.DNS, first.IPs, time.Now().Add(360*24*time.Hour)) {
		t.Fatal("isCurrent accepted a leaf that expires within seven days")
	}
	if !isCurrent(paths, first.DNS, first.IPs, time.Now()) {
		t.Fatal("isCurrent rejected a freshly issued certificate")
	}
}

func mustReadKey(t *testing.T, path string) *rsa.PrivateKey {
	t.Helper()
	key, err := readRSAKeyPEM(path)
	if err != nil {
		t.Fatalf("read RSA key %s: %v", path, err)
	}
	return key
}

func TestEnsureRegeneratesUnusableCA(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDER_TLS_DIR", dir)
	first, err := Ensure(false, true)
	if err != nil {
		t.Fatal(err)
	}
	paths := pathsFor(dir)
	if err := os.WriteFile(paths.CACert, []byte("damaged CA certificate"), 0o644); err != nil {
		t.Fatal(err)
	}
	repaired, err := Ensure(false, true)
	if err != nil {
		t.Fatalf("Ensure(damaged CA) error = %v", err)
	}
	if !repaired.Generated {
		t.Fatal("damaged CA should cause regeneration")
	}
	if repaired.CAFingerprint == first.CAFingerprint {
		t.Fatal("damaged CA fingerprint did not change")
	}
	caCert, err := readCertificatePEM(repaired.CACert)
	if err != nil {
		t.Fatal(err)
	}
	caKey, err := readRSAKeyPEM(repaired.CAKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateCA(caCert, caKey, time.Now()); err != nil {
		t.Fatalf("regenerated CA invalid: %v", err)
	}
	leaf, err := readCertificatePEM(repaired.Cert)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateLeaf(leaf, mustReadKey(t, repaired.Key), caCert, repaired.DNS, repaired.IPs, time.Now()); err != nil {
		t.Fatalf("leaf signed by regenerated CA invalid: %v", err)
	}
	der, err := os.ReadFile(repaired.CACer)
	if err != nil || !slices.Equal(der, caCert.Raw) {
		t.Fatalf("regenerated DER export mismatch: %v", err)
	}
}
