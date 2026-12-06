package workerlink

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/websocket"
)

const workerPrefix = "/api/worker"

// Connect dials the gateway and serves Agents calls until cancellation or disconnect.
func Connect(ctx context.Context, origin *url.URL, id, token string, agents http.Handler) error {
	endpoint := origin.JoinPath(workerPrefix, "v1/machines", id, "connect")
	endpoint.Scheme = "wss"
	if origin.Scheme == "http" {
		endpoint.Scheme = "ws"
	}
	config, err := websocket.NewConfig(endpoint.String(), origin.String())
	if err != nil {
		return errors.New("invalid worker gateway")
	}
	config.Protocol = []string{protocol}
	config.Header.Set("Authorization", "Bearer "+token)
	dial, cancel := context.WithTimeout(ctx, handshakeTimeout)
	conn, err := config.DialContext(dial)
	cancel()
	if err != nil {
		return errors.New("worker gateway connection failed")
	}
	conn.PayloadType = websocket.BinaryFrame
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	server := http2.Server{ReadIdleTimeout: readIdle, PingTimeout: handshakeTimeout, WriteByteTimeout: handshakeTimeout}
	server.ServeConn(conn, &http2.ServeConnOpts{Context: ctx, Handler: agents})
	return ctx.Err()
}
