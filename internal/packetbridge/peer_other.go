//go:build !windows && !linux

package packetbridge

import (
	"context"
	"net"
)

func AuthorizeQEMUPeer(context.Context, net.Conn, string, string) error { return Available() }

func authorizePeer(context.Context, net.Conn, Config) error { return Available() }
