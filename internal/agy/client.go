package agy

import (
	"context"
	"errors"

	"github.com/keel-cli/keel/internal/cli"
)

type Client struct {
	cfg cli.Config
}

func NewClient(cfg cli.Config) *Client {
	return &Client{cfg: cfg}
}

func (c *Client) Invoke(ctx context.Context, req CallRequest) (CallOutcome, error) {
	return CallOutcome{}, errors.New("not implemented")
}

func ExtractStructuredJSON(stdout []byte) ([]byte, error) {
	return nil, errors.New("not implemented")
}
