package api

import (
	"net/http"
	"strconv"
	"strings"

	"xder-chat-bot/server/internal/domain"
)

func validateHost(host string, allowLAN bool) error {
	if host == "" {
		return domain.NewRequestError(http.StatusForbidden, "Host is not allowed")
	}
	normalized := strings.ToLower(host)
	if isLoopbackHost(normalized) || (allowLAN && isPrivateLANHost(normalized)) {
		return nil
	}
	return domain.NewRequestError(http.StatusForbidden, "Host is not allowed")
}

func validHostPort(port string) bool {
	if port == "" || len(port) > 5 {
		return false
	}
	for index := 0; index < len(port); index++ {
		if port[index] < '0' || port[index] > '9' {
			return false
		}
	}
	number, err := strconv.Atoi(port)
	return err == nil && number >= 1 && number <= 65535
}

// splitHostPortOnly handles plain hostnames/IPv4 with an optional single port.
// IPv6, userinfo, trailing dots and suffix tricks are never accepted.
func splitHostPortOnly(host string) (string, bool) {
	if host == "" || strings.ContainsAny(host, "[]@/\\ \t\r\n") {
		return "", false
	}
	colon := strings.IndexByte(host, ':')
	if colon < 0 {
		return host, true
	}
	if strings.IndexByte(host[colon+1:], ':') >= 0 {
		return "", false
	}
	if !validHostPort(host[colon+1:]) {
		return "", false
	}
	return host[:colon], true
}

func isLoopbackHost(host string) bool {
	base, ok := splitHostPortOnly(host)
	if !ok {
		return false
	}
	return base == "localhost" || base == "127.0.0.1"
}

func parseIPv4Octet(part string) (int, bool) {
	if part == "" || len(part) > 3 {
		return 0, false
	}
	if len(part) > 1 && part[0] == '0' {
		return 0, false
	}
	value := 0
	for index := 0; index < len(part); index++ {
		character := part[index]
		if character < '0' || character > '9' {
			return 0, false
		}
		value = value*10 + int(character-'0')
	}
	if value > 255 {
		return 0, false
	}
	return value, true
}

func isPrivateLANHost(host string) bool {
	base, ok := splitHostPortOnly(host)
	if !ok {
		return false
	}
	parts := strings.Split(base, ".")
	if len(parts) != 4 {
		return false
	}
	octets := [4]int{}
	for index, part := range parts {
		value, valid := parseIPv4Octet(part)
		if !valid {
			return false
		}
		octets[index] = value
	}
	first, second := octets[0], octets[1]
	return first == 10 ||
		(first == 172 && second >= 16 && second <= 31) ||
		(first == 192 && second == 168)
}

func validateSameOrigin(request *http.Request) error {
	origins := request.Header.Values("Origin")
	if len(origins) > 0 {
		if len(origins) != 1 {
			return domain.NewRequestError(http.StatusForbidden, "Request must be same-origin")
		}
		origin := origins[0]
		host := request.Host
		if !strings.EqualFold(origin, "http://"+host) && !strings.EqualFold(origin, "https://"+host) {
			return domain.NewRequestError(http.StatusForbidden, "Request must be same-origin")
		}
	}
	sites := request.Header.Values("Sec-Fetch-Site")
	if len(sites) > 0 {
		if len(sites) != 1 || (sites[0] != "same-origin" && sites[0] != "none") {
			return domain.NewRequestError(http.StatusForbidden, "Request must be same-origin")
		}
	}
	return nil
}
