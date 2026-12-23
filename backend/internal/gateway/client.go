// Package gateway передает текстовые кадры через Yandex API Gateway.
package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

const connections = "https://apigateway-connections.api.cloud.yandex.net/apigateways/websocket/v1/connections/"
const metadata = "http://169.254.169.254/computeMetadata/v1/instance/service-accounts/default/token"

type Client struct{ http *http.Client }

func New() Client {
	// Ни запрос к метаданным ВМ, ни токен не должны уходить прокси или по редиректу.
	return Client{&http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{IdleConnTimeout: time.Minute},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c Client) call(ctx context.Context, method, path string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadata, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var token struct {
		Value string `json:"access_token"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&token) != nil || token.Value == "" {
		return errors.New("нет токена сервисного аккаунта")
	}
	req, err = http.NewRequestWithContext(ctx, method, connections+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token.Value)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 && !(method == http.MethodDelete && res.StatusCode == 404) {
		return errors.New("ошибка WebSocket API")
	}
	return nil
}

func (c Client) Send(ctx context.Context, id string, frame []byte) error {
	body, err := json.Marshal(struct {
		Type string `json:"type"`
		Data []byte `json:"data"`
	}{"TEXT", frame})
	if err != nil {
		return err
	}
	return c.call(ctx, http.MethodPost, id+":send", body)
}

func (c Client) Disconnect(ctx context.Context, id string) error {
	return c.call(ctx, http.MethodDelete, id, nil)
}
