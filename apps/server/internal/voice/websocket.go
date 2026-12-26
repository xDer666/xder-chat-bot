package voice

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	webSocketGUID   = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	maxWebSocketMsg = 16 << 20
)

var errWebSocketClosed = errors.New("websocket closed")

// WebSocket is the small RFC 6455 subset used between Go and Breeze and
// between the local browser and Go: text JSON, binary PCM, ping/pong and close.
type WebSocket struct {
	conn    net.Conn
	reader  *bufio.Reader
	client  bool
	writeMu sync.Mutex
}

func webSocketAccept(key string) string {
	sum := sha1.Sum([]byte(key + webSocketGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func hasHeaderToken(value, token string) bool {
	for _, part := range strings.Split(value, ",") {
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return true
		}
	}
	return false
}

// AcceptWebSocket upgrades a same-origin HTTP request to a WebSocket.
func AcceptWebSocket(writer http.ResponseWriter, request *http.Request) (*WebSocket, error) {
	if request.Method != http.MethodGet || !hasHeaderToken(request.Header.Get("Connection"), "upgrade") || !strings.EqualFold(request.Header.Get("Upgrade"), "websocket") {
		return nil, errors.New("invalid websocket upgrade")
	}
	key := strings.TrimSpace(request.Header.Get("Sec-WebSocket-Key"))
	if key == "" || request.Header.Get("Sec-WebSocket-Version") != "13" {
		return nil, errors.New("invalid websocket handshake")
	}
	conn, rw, err := http.NewResponseController(writer).Hijack()
	if err != nil {
		return nil, err
	}
	response := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + webSocketAccept(key) + "\r\n\r\n"
	if _, err := rw.WriteString(response); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &WebSocket{conn: conn, reader: rw.Reader}, nil
}

// DialWebSocket connects to the loopback Breeze speech-session WebSocket.
func DialWebSocket(ctx context.Context, endpoint string) (*WebSocket, error) {
	target, err := url.Parse(endpoint)
	if err != nil || target.Scheme != "ws" || target.Host == "" {
		return nil, errors.New("invalid websocket url")
	}
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", target.Host)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(10 * time.Second)
	if value, ok := ctx.Deadline(); ok && value.Before(deadline) {
		deadline = value
	}
	_ = conn.SetDeadline(deadline)
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		_ = conn.Close()
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	path := target.RequestURI()
	if path == "" {
		path = "/"
	}
	request := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", path, target.Host, key)
	if _, err := io.WriteString(conn, request); err != nil {
		_ = conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	fields := strings.Fields(status)
	if len(fields) < 2 || fields[1] != "101" {
		_ = conn.Close()
		return nil, fmt.Errorf("websocket upgrade status %q", strings.TrimSpace(status))
	}
	header, err := textproto.NewReader(reader).ReadMIMEHeader()
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if !hasHeaderToken(header.Get("Connection"), "upgrade") || !strings.EqualFold(header.Get("Upgrade"), "websocket") || header.Get("Sec-WebSocket-Accept") != webSocketAccept(key) {
		_ = conn.Close()
		return nil, errors.New("invalid websocket upgrade response")
	}
	_ = conn.SetDeadline(time.Time{})
	return &WebSocket{conn: conn, reader: reader, client: true}, nil
}

func (w *WebSocket) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	var header [2]byte
	if _, err = io.ReadFull(w.reader, header[:]); err != nil {
		return
	}
	fin = header[0]&0x80 != 0
	opcode = header[0] & 0x0f
	masked := header[1]&0x80 != 0
	length := uint64(header[1] & 0x7f)
	switch length {
	case 126:
		var extended [2]byte
		if _, err = io.ReadFull(w.reader, extended[:]); err != nil {
			return
		}
		length = uint64(binary.BigEndian.Uint16(extended[:]))
	case 127:
		var extended [8]byte
		if _, err = io.ReadFull(w.reader, extended[:]); err != nil {
			return
		}
		length = binary.BigEndian.Uint64(extended[:])
	}
	if length > maxWebSocketMsg {
		return false, 0, nil, errors.New("websocket frame too large")
	}
	var mask [4]byte
	if masked {
		if _, err = io.ReadFull(w.reader, mask[:]); err != nil {
			return
		}
	}
	payload = make([]byte, int(length))
	if _, err = io.ReadFull(w.reader, payload); err != nil {
		return
	}
	if masked {
		for index := range payload {
			payload[index] ^= mask[index%4]
		}
	}
	return
}

// ReadMessage returns one complete text (1) or binary (2) message.
func (w *WebSocket) ReadMessage() (byte, []byte, error) {
	var message []byte
	var messageOpcode byte
	for {
		fin, opcode, payload, err := w.readFrame()
		if err != nil {
			return 0, nil, err
		}
		switch opcode {
		case 8:
			return 0, nil, errWebSocketClosed
		case 9:
			_ = w.writeFrame(10, payload)
			continue
		case 10:
			continue
		case 0:
			if messageOpcode == 0 || len(message)+len(payload) > maxWebSocketMsg {
				return 0, nil, errors.New("invalid websocket continuation")
			}
			message = append(message, payload...)
			if fin {
				return messageOpcode, message, nil
			}
		case 1, 2:
			if messageOpcode != 0 {
				return 0, nil, errors.New("interleaved websocket message")
			}
			if fin {
				return opcode, payload, nil
			}
			messageOpcode = opcode
			message = append(message[:0], payload...)
		default:
			return 0, nil, errors.New("unsupported websocket opcode")
		}
	}
}

func (w *WebSocket) writeFrame(opcode byte, payload []byte) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	header := make([]byte, 0, 14)
	header = append(header, 0x80|opcode)
	maskBit := byte(0)
	if w.client {
		maskBit = 0x80
	}
	length := len(payload)
	switch {
	case length <= 125:
		header = append(header, maskBit|byte(length))
	case length <= 65535:
		header = append(header, maskBit|126, byte(length>>8), byte(length))
	default:
		header = append(header, maskBit|127)
		var extended [8]byte
		binary.BigEndian.PutUint64(extended[:], uint64(length))
		header = append(header, extended[:]...)
	}
	data := payload
	if w.client {
		mask := make([]byte, 4)
		if _, err := rand.Read(mask); err != nil {
			return err
		}
		header = append(header, mask...)
		data = make([]byte, length)
		for index := range payload {
			data[index] = payload[index] ^ mask[index%4]
		}
	}
	if err := writeAll(w.conn, header); err != nil {
		return err
	}
	return writeAll(w.conn, data)
}

func writeAll(conn net.Conn, data []byte) error {
	for len(data) > 0 {
		count, err := conn.Write(data)
		if err != nil {
			return err
		}
		if count == 0 {
			return io.ErrShortWrite
		}
		data = data[count:]
	}
	return nil
}

func (w *WebSocket) WriteText(payload []byte) error {
	return w.writeFrame(1, payload)
}

func (w *WebSocket) WriteBinary(payload []byte) error {
	return w.writeFrame(2, payload)
}

func (w *WebSocket) Close() error {
	return w.conn.Close()
}

func (w *WebSocket) SetReadDeadline(deadline time.Time) error {
	return w.conn.SetReadDeadline(deadline)
}
