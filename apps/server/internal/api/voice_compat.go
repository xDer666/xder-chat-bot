package api

import "strings"

// decodeNodeBase64 mirrors Buffer.from(value, "base64") for the legacy tests
// that remained in the API package after voice routes moved to the plugin.
func decodeNodeBase64(value string) []byte {
	if padding := strings.IndexByte(value, '='); padding >= 0 {
		value = value[:padding]
	}
	decoded := make([]byte, 0, len(value)*3/4)
	var quartet [4]byte
	count := 0
	for index := 0; index < len(value); index++ {
		character := value[index]
		var sextet byte
		switch {
		case character >= 'A' && character <= 'Z':
			sextet = character - 'A'
		case character >= 'a' && character <= 'z':
			sextet = character - 'a' + 26
		case character >= '0' && character <= '9':
			sextet = character - '0' + 52
		case character == '+' || character == '-':
			sextet = 62
		case character == '/' || character == '_':
			sextet = 63
		default:
			continue
		}
		quartet[count] = sextet
		count++
		if count == 4 {
			decoded = append(decoded, quartet[0]<<2|quartet[1]>>4, quartet[1]<<4|quartet[2]>>2, quartet[2]<<6|quartet[3])
			count = 0
		}
	}
	switch count {
	case 2:
		decoded = append(decoded, quartet[0]<<2|quartet[1]>>4)
	case 3:
		decoded = append(decoded, quartet[0]<<2|quartet[1]>>4, quartet[1]<<4|quartet[2]>>2)
	}
	return decoded
}
