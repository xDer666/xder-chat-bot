// Package localcert creates and reuses the local CA and HTTPS server
// certificate without invoking PowerShell or OpenSSL.
package localcert

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"xder-chat-bot/server/internal/config"
)

const (
	caCommonName          = "XDerChatBot Local CA"
	leafCommonName        = "XDerChatBot Local Server"
	caKeyBits             = 3072
	leafKeyBits           = 2048
	caLifetimeYears       = 10
	leafLifetimeDays      = 365
	renewalMargin         = 7 * 24 * time.Hour
	certificateTimeLayout = "2006-01-02T15:04:05.000Z"
)

// Set describes the certificate files after Ensure completes.
type Set struct {
	Dir           string
	CACert        string
	CAKey         string
	CACer         string
	Cert          string
	Key           string
	Info          string
	DNS           []string
	IPs           []string
	Generated     bool
	CAFingerprint string
	LeafValidTo   string
}

type certificatePaths struct {
	CACert string
	CAKey  string
	CACer  string
	Cert   string
	Key    string
	Info   string
}

type serverInfo struct {
	DNS         []string `json:"dns"`
	IPs         []string `json:"ips"`
	GeneratedAt string   `json:"generatedAt"`
}

var ensureMu sync.Mutex

func pathsFor(dir string) certificatePaths {
	return certificatePaths{
		CACert: filepath.Join(dir, "ca.crt"),
		CAKey:  filepath.Join(dir, "ca.key"),
		CACer:  filepath.Join(dir, "xder-local-ca.cer"),
		Cert:   filepath.Join(dir, "server.crt"),
		Key:    filepath.Join(dir, "server.key"),
		Info:   filepath.Join(dir, "server-info.json"),
	}
}

func resolveDirectory() (string, error) {
	dir := config.CertificateDirectory()
	if dir != "" {
		return dir, nil
	}
	if _, err := config.ReadDataDir(); err != nil {
		return "", fmt.Errorf("读取数据目录失败：%w", err)
	}
	return "", errors.New("无法确定证书目录")
}

func lanAddresses() ([]string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list network interfaces: %w", err)
	}
	found := make(map[string]struct{})
	for _, iface := range interfaces {
		addresses, addrErr := iface.Addrs()
		if addrErr != nil {
			// A volatile virtual interface disappearing must not block the server
			// from generating certificates for the remaining interfaces.
			continue
		}
		for _, address := range addresses {
			var ip net.IP
			switch value := address.(type) {
			case *net.IPNet:
				ip = value.IP
			case *net.IPAddr:
				ip = value.IP
			}
			if ip == nil {
				continue
			}
			ipv4 := ip.To4()
			if ipv4 == nil || ipv4.IsLoopback() {
				continue
			}
			found[ipv4.String()] = struct{}{}
		}
	}
	result := make([]string, 0, len(found))
	for address := range found {
		result = append(result, address)
	}
	sort.Strings(result)
	return result, nil
}

func desiredNames() (dns, ips []string, err error) {
	machine, err := os.Hostname()
	if err != nil {
		return nil, nil, fmt.Errorf("read hostname: %w", err)
	}
	dnsSet := map[string]struct{}{"localhost": {}}
	if machine != "" && machine != "localhost" {
		dnsSet[machine] = struct{}{}
	}
	dns = make([]string, 0, len(dnsSet))
	for name := range dnsSet {
		dns = append(dns, name)
	}
	sort.Strings(dns)

	ipSet := map[string]struct{}{"127.0.0.1": {}, "::1": {}}
	lan, err := lanAddresses()
	if err != nil {
		return nil, nil, err
	}
	for _, address := range lan {
		ipSet[address] = struct{}{}
	}
	ips = make([]string, 0, len(ipSet))
	for address := range ipSet {
		ips = append(ips, address)
	}
	sort.Strings(ips)
	return dns, ips, nil
}

func rsaPublicKeysEqual(a, b *rsa.PublicKey) bool {
	return a != nil && b != nil && a.N != nil && b.N != nil && a.E == b.E && a.N.Cmp(b.N) == 0
}

func readCertificatePEM(path string) (*x509.Certificate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("%s does not contain a CERTIFICATE PEM block", filepath.Base(path))
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse certificate %s: %w", filepath.Base(path), err)
	}
	return cert, nil
}

func readRSAKeyPEM(path string) (*rsa.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("%s does not contain a PEM private key", filepath.Base(path))
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("%s does not contain an RSA private key", filepath.Base(path))
		}
		return rsaKey, nil
	}
	if rsaKey, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return rsaKey, nil
	}
	return nil, fmt.Errorf("parse private key %s: unsupported format", filepath.Base(path))
}

func validateCA(ca *x509.Certificate, key *rsa.PrivateKey, now time.Time) error {
	if ca == nil || key == nil {
		return errors.New("CA certificate or private key is missing")
	}
	publicKey, ok := ca.PublicKey.(*rsa.PublicKey)
	if !ok || !rsaPublicKeysEqual(publicKey, &key.PublicKey) {
		return errors.New("CA private key does not match its certificate")
	}
	if !ca.BasicConstraintsValid || !ca.IsCA {
		return errors.New("certificate does not have CA basic constraints")
	}
	if ca.KeyUsage&x509.KeyUsageCertSign == 0 {
		return errors.New("CA certificate does not permit certificate signing")
	}
	if err := ca.CheckSignatureFrom(ca); err != nil {
		return fmt.Errorf("CA self-signature is invalid: %w", err)
	}
	if now.Before(ca.NotBefore) {
		return errors.New("CA certificate is not yet valid")
	}
	if ca.NotAfter.Sub(now) <= renewalMargin {
		return errors.New("CA certificate expires within seven days")
	}
	return nil
}

func certificateSANMatches(cert *x509.Certificate, dns, ips []string) bool {
	certDNS := append([]string(nil), cert.DNSNames...)
	sort.Strings(certDNS)
	if !slices.Equal(certDNS, dns) {
		return false
	}
	certIPs := make([]string, 0, len(cert.IPAddresses))
	for _, address := range cert.IPAddresses {
		certIPs = append(certIPs, address.String())
	}
	sort.Strings(certIPs)
	return slices.Equal(certIPs, ips)
}

func validateLeaf(leaf *x509.Certificate, key *rsa.PrivateKey, ca *x509.Certificate, dns, ips []string, now time.Time) error {
	if leaf == nil || key == nil || ca == nil {
		return errors.New("server certificate, private key, or CA is missing")
	}
	if leaf.IsCA {
		return errors.New("server certificate must not be a CA")
	}
	if err := leaf.CheckSignatureFrom(ca); err != nil {
		return fmt.Errorf("server certificate signature is invalid: %w", err)
	}
	publicKey, ok := leaf.PublicKey.(*rsa.PublicKey)
	if !ok || !rsaPublicKeysEqual(publicKey, &key.PublicKey) {
		return errors.New("server private key does not match its certificate")
	}
	if now.Before(leaf.NotBefore) {
		return errors.New("server certificate is not yet valid")
	}
	if leaf.NotAfter.Sub(now) <= renewalMargin {
		return errors.New("server certificate expires within seven days")
	}
	if !certificateSANMatches(leaf, dns, ips) {
		return errors.New("server certificate SAN does not match desired names")
	}
	return nil
}

func isCurrent(paths certificatePaths, dns, ips []string, now time.Time) bool {
	infoBytes, err := os.ReadFile(paths.Info)
	if err != nil {
		return false
	}
	var info serverInfo
	if err := json.Unmarshal(infoBytes, &info); err != nil {
		return false
	}
	if !slices.Equal(info.DNS, dns) || !slices.Equal(info.IPs, ips) {
		return false
	}
	caCert, err := readCertificatePEM(paths.CACert)
	if err != nil {
		return false
	}
	caKey, err := readRSAKeyPEM(paths.CAKey)
	if err != nil {
		return false
	}
	if err := validateCA(caCert, caKey, now); err != nil {
		return false
	}
	certDER, err := os.ReadFile(paths.CACer)
	if err != nil || !bytes.Equal(certDER, caCert.Raw) {
		return false
	}
	leafCert, err := readCertificatePEM(paths.Cert)
	if err != nil {
		return false
	}
	leafKey, err := readRSAKeyPEM(paths.Key)
	if err != nil {
		return false
	}
	return validateLeaf(leafCert, leafKey, caCert, dns, ips, now) == nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".xder-cert-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	removeTemp := true
	defer func() {
		if removeTemp {
			_ = os.Remove(tempName)
		}
	}()
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tempName, perm); err != nil {
		return err
	}
	if err := os.Rename(tempName, path); err != nil {
		return err
	}
	removeTemp = false
	return nil
}

func randomSerialNumber() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, fmt.Errorf("generate certificate serial number: %w", err)
	}
	if serial.Sign() == 0 {
		serial.SetInt64(1)
	}
	return serial, nil
}

func encodeCertificatePEM(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func encodePrivateKeyPEM(key *rsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("marshal private key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

func generateCA(paths certificatePaths, now time.Time) (*x509.Certificate, *rsa.PrivateKey, error) {
	key, err := rsa.GenerateKey(rand.Reader, caKeyBits)
	if err != nil {
		return nil, nil, fmt.Errorf("generate CA private key: %w", err)
	}
	serial, err := randomSerialNumber()
	if err != nil {
		return nil, nil, err
	}
	now = now.UTC()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: caCommonName},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(caLifetimeYears, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
		SignatureAlgorithm:    x509.SHA256WithRSA,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("create CA certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, fmt.Errorf("parse generated CA certificate: %w", err)
	}
	keyPEM, err := encodePrivateKeyPEM(key)
	if err != nil {
		return nil, nil, err
	}
	if err := writeFileAtomic(paths.CAKey, keyPEM, 0o600); err != nil {
		return nil, nil, fmt.Errorf("write CA private key: %w", err)
	}
	if err := writeFileAtomic(paths.CACert, encodeCertificatePEM(der), 0o644); err != nil {
		return nil, nil, fmt.Errorf("write CA certificate: %w", err)
	}
	if err := writeFileAtomic(paths.CACer, cert.Raw, 0o644); err != nil {
		return nil, nil, fmt.Errorf("write DER CA certificate: %w", err)
	}
	return cert, key, nil
}

func ensureCA(paths certificatePaths, now time.Time) (*x509.Certificate, *rsa.PrivateKey, error) {
	caCert, err := readCertificatePEM(paths.CACert)
	if err == nil {
		caKey, keyErr := readRSAKeyPEM(paths.CAKey)
		if keyErr == nil && validateCA(caCert, caKey, now) == nil {
			existingDER, derErr := os.ReadFile(paths.CACer)
			if derErr != nil || !bytes.Equal(existingDER, caCert.Raw) {
				if err := writeFileAtomic(paths.CACer, caCert.Raw, 0o644); err != nil {
					return nil, nil, fmt.Errorf("write DER CA certificate: %w", err)
				}
			}
			if err := os.Chmod(paths.CAKey, 0o600); err != nil {
				return nil, nil, fmt.Errorf("secure CA private key permissions: %w", err)
			}
			return caCert, caKey, nil
		}
	}
	return generateCA(paths, now)
}

func parseIPAddresses(ips []string) ([]net.IP, error) {
	result := make([]net.IP, 0, len(ips))
	for _, raw := range ips {
		ip := net.ParseIP(raw)
		if ip == nil {
			return nil, fmt.Errorf("invalid IP address %q", raw)
		}
		if ipv4 := ip.To4(); ipv4 != nil {
			result = append(result, ipv4)
		} else if ipv6 := ip.To16(); ipv6 != nil {
			result = append(result, ipv6)
		} else {
			return nil, fmt.Errorf("invalid IP address %q", raw)
		}
	}
	return result, nil
}

func generateLeaf(paths certificatePaths, ca *x509.Certificate, caKey *rsa.PrivateKey, dns, ips []string, now time.Time) (*x509.Certificate, error) {
	ipAddresses, err := parseIPAddresses(ips)
	if err != nil {
		return nil, err
	}
	key, err := rsa.GenerateKey(rand.Reader, leafKeyBits)
	if err != nil {
		return nil, fmt.Errorf("generate server private key: %w", err)
	}
	serial, err := randomSerialNumber()
	if err != nil {
		return nil, err
	}
	now = now.UTC()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: leafCommonName},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(time.Duration(leafLifetimeDays) * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		DNSNames:              append([]string(nil), dns...),
		IPAddresses:           ipAddresses,
		SignatureAlgorithm:    x509.SHA256WithRSA,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, &key.PublicKey, caKey)
	if err != nil {
		return nil, fmt.Errorf("create server certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse generated server certificate: %w", err)
	}
	keyPEM, err := encodePrivateKeyPEM(key)
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(paths.Key, keyPEM, 0o600); err != nil {
		return nil, fmt.Errorf("write server private key: %w", err)
	}
	if err := writeFileAtomic(paths.Cert, encodeCertificatePEM(der), 0o644); err != nil {
		return nil, fmt.Errorf("write server certificate: %w", err)
	}
	return cert, nil
}

func certificateFingerprint(cert *x509.Certificate) string {
	digest := sha256.Sum256(cert.Raw)
	parts := make([]string, len(digest))
	for index, value := range digest {
		parts[index] = fmt.Sprintf("%02X", value)
	}
	return strings.Join(parts, ":")
}

func formatCertificateTime(value time.Time) string {
	return value.UTC().Format(certificateTimeLayout)
}

func printSet(w io.Writer, set Set) {
	if set.Generated {
		fmt.Fprintln(w, "[cert] 已生成/更新证书（CA 保持不变）")
	} else {
		fmt.Fprintln(w, "[cert] 证书已是最新")
	}
	fmt.Fprintf(w, "[cert] 证书目录: %s\n", set.Dir)
	fmt.Fprintf(w, "[cert] 根证书（安装到设备）: %s\n", set.CACer)
	fmt.Fprintf(w, "[cert] 服务器证书覆盖: DNS %s / IP %s\n", strings.Join(set.DNS, ", "), strings.Join(set.IPs, ", "))
	fmt.Fprintf(w, "[cert] 根证书 SHA-256: %s\n", set.CAFingerprint)
	fmt.Fprintf(w, "[cert] 服务器证书有效期至: %s\n", set.LeafValidTo)
}

// Ensure creates or renews the local CA and server certificate. A valid CA is
// reused across leaf renewals; --force only forces reissuing the leaf. The
// operation is serialized to protect files against concurrent callers.
func Ensure(force, quiet bool) (Set, error) {
	ensureMu.Lock()
	defer ensureMu.Unlock()

	dir, err := resolveDirectory()
	if err != nil {
		return Set{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Set{}, fmt.Errorf("创建证书目录失败：%w", err)
	}
	paths := pathsFor(dir)
	dns, ips, err := desiredNames()
	if err != nil {
		return Set{}, fmt.Errorf("读取本机网络信息失败：%w", err)
	}
	now := time.Now().UTC()
	generated := force
	if !force {
		generated = !isCurrent(paths, dns, ips, now)
	}
	if generated {
		caCert, caKey, err := ensureCA(paths, now)
		if err != nil {
			return Set{}, fmt.Errorf("准备本地 CA 失败：%w", err)
		}
		if _, err := generateLeaf(paths, caCert, caKey, dns, ips, now); err != nil {
			return Set{}, fmt.Errorf("签发服务器证书失败：%w", err)
		}
		info := serverInfo{
			DNS:         append([]string(nil), dns...),
			IPs:         append([]string(nil), ips...),
			GeneratedAt: formatCertificateTime(time.Now().UTC()),
		}
		infoBytes, err := json.MarshalIndent(info, "", "  ")
		if err != nil {
			return Set{}, fmt.Errorf("序列化服务器证书信息失败：%w", err)
		}
		infoBytes = append(infoBytes, '\n')
		if err := writeFileAtomic(paths.Info, infoBytes, 0o644); err != nil {
			return Set{}, fmt.Errorf("写入服务器证书信息失败：%w", err)
		}
	}

	if err := os.Chmod(paths.CAKey, 0o600); err != nil {
		return Set{}, fmt.Errorf("设置 CA 私钥权限失败：%w", err)
	}
	if err := os.Chmod(paths.Key, 0o600); err != nil {
		return Set{}, fmt.Errorf("设置服务器私钥权限失败：%w", err)
	}
	caCert, err := readCertificatePEM(paths.CACert)
	if err != nil {
		return Set{}, fmt.Errorf("读取本地 CA 证书失败：%w", err)
	}
	leafCert, err := readCertificatePEM(paths.Cert)
	if err != nil {
		return Set{}, fmt.Errorf("读取服务器证书失败：%w", err)
	}
	result := Set{
		Dir:           dir,
		CACert:        paths.CACert,
		CAKey:         paths.CAKey,
		CACer:         paths.CACer,
		Cert:          paths.Cert,
		Key:           paths.Key,
		Info:          paths.Info,
		DNS:           append([]string(nil), dns...),
		IPs:           append([]string(nil), ips...),
		Generated:     generated,
		CAFingerprint: certificateFingerprint(caCert),
		LeafValidTo:   formatCertificateTime(leafCert.NotAfter),
	}
	if !quiet {
		printSet(os.Stdout, result)
	}
	return result, nil
}
