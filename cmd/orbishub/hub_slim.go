//go:build agent_slim

package main

import (
	"context"
	"errors"
)

var errAgentSlimOnly = errors.New("this binary was built with -tags agent_slim (agent and tuning-helper only)")

func runACMEIssue() error {
	return errAgentSlimOnly
}

func runHub(context.Context, context.CancelFunc, []string) error {
	return errAgentSlimOnly
}
