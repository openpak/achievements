// Package core is the achievements service's client of the account core: the universal event
// stream a new unlock is announced on. Achievements never stores a friendship and never invents
// an event the core did not countersign.
package core

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	accountv1 "github.com/openpak/account-api/openpak/account/v1"
)

type Client struct {
	events accountv1.EventsClient
	key    string
}

// Dial opens the core connection. Insecure on purpose: the internal network is the boundary.
func Dial(addr, internalKey string) (*Client, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("achievements: core dial: %w", err)
	}
	return New(accountv1.NewEventsClient(conn), internalKey), nil
}

// New builds a client on an existing stub; tests hand it a bufconn-backed one.
func New(events accountv1.EventsClient, internalKey string) *Client {
	return &Client{events: events, key: internalKey}
}

// Announce places "achievement.unlocked" on the core's stream: account_id = the player,
// subject_id = "<title>/<achievement>". Names and points never ride the event; readers fetch
// them here.
func (c *Client) Announce(ctx context.Context, account, subject string) error {
	rctx, cancel := context.WithTimeout(metadata.AppendToOutgoingContext(ctx, "x-internal-key", c.key), 5*time.Second)
	defer cancel()
	_, err := c.events.EmitEvent(rctx, &accountv1.EmitEventRequest{Type: "achievement.unlocked", AccountId: account, SubjectId: subject})
	return err
}
