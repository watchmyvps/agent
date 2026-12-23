// Package sender envía las métricas al backend con reintentos cortos.
package sender

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

type Sender struct {
	endpoint  string
	token     string
	userAgent string
	client    *http.Client
}

// Error de respuesta del backend. Retryable indica si vale la pena volver a intentar.
type ResponseError struct {
	Status    int
	Retryable bool
	Message   string
}

func (e *ResponseError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Status, e.Message) }

func New(endpoint, token, userAgent string) *Sender {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = dialPreferringIPv4
	return &Sender{endpoint: endpoint, token: token, userAgent: userAgent, client: &http.Client{Timeout: 10 * time.Second, Transport: transport}}
}

// dialPreferringIPv4 se conecta por IPv4 y, si no se puede, por lo que haya. WatchMyVPS prueba desde fuera los puertos de la dirección
// que ve aquí, y un puerto puede estar abierto solo en IPv4.
func dialPreferringIPv4(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: 4 * time.Second, KeepAlive: 30 * time.Second}
	if connection, err := dialer.DialContext(ctx, "tcp4", address); err == nil {
		return connection, nil
	}
	return dialer.DialContext(ctx, network, address)
}

// Los reintentos caben dentro de un intervalo de 60 s; si fallan todos, el siguiente envío lleva datos frescos.
var retryDelays = []time.Duration{0, 3 * time.Second, 10 * time.Second}

// Send envía una lectura. Errores de red y 5xx se reintentan; token inválido o datos rechazados no.
func (s *Sender) Send(ctx context.Context, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var lastErr error
	for _, delay := range retryDelays {
		if delay > 0 {
			select {
			case <-ctx.Done():
				return errors.Join(lastErr, ctx.Err())
			case <-time.After(delay):
			}
		}
		lastErr = s.post(ctx, body)
		var responseErr *ResponseError
		if lastErr == nil || (errors.As(lastErr, &responseErr) && !responseErr.Retryable) {
			return lastErr
		}
	}
	return lastErr
}

func (s *Sender) post(ctx context.Context, body []byte) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint+"/v1/ingest", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+s.token)
	request.Header.Set("User-Agent", s.userAgent)

	response, err := s.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	detail, _ := io.ReadAll(io.LimitReader(response.Body, 512))
	message := strings.TrimSpace(string(detail))

	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		return nil
	case response.StatusCode == http.StatusUnauthorized:
		return &ResponseError{Status: 401, Message: "token inválido o servidor borrado del panel"}
	case response.StatusCode == http.StatusTooManyRequests:
		return &ResponseError{Status: 429, Message: "envíos demasiado seguidos, se espera al siguiente intervalo"}
	case response.StatusCode >= 400 && response.StatusCode < 500:
		return &ResponseError{Status: response.StatusCode, Message: message}
	default:
		return &ResponseError{Status: response.StatusCode, Retryable: true, Message: message}
	}
}
