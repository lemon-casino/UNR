//go:build windows

package control

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func currentUserScope() string {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return "unknown"
	}
	sum := sha256.Sum256([]byte(user.User.Sid.String()))
	return hex.EncodeToString(sum[:8])
}

type Server struct {
	listener net.Listener
	handler  Handler
	cancel   context.CancelFunc

	mu    sync.Mutex
	conns map[net.Conn]struct{}
	wg    sync.WaitGroup
}

func Listen(handler Handler) (*Server, error) {
	return ListenAt(PipeName(), handler)
}

func ListenAt(pipeName string, handler Handler) (*Server, error) {
	if handler == nil {
		return nil, errors.New("control handler is required")
	}
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("read current user SID: %w", err)
	}
	descriptor := "D:P(A;;GA;;;" + user.User.Sid.String() + ")"
	listener, err := winio.ListenPipe(pipeName, &winio.PipeConfig{
		SecurityDescriptor: descriptor,
		InputBufferSize:    64 * 1024,
		OutputBufferSize:   64 * 1024,
	})
	if err != nil {
		return nil, fmt.Errorf("listen on the Lemon-UNR control pipe: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{listener: listener, handler: handler, cancel: cancel, conns: make(map[net.Conn]struct{})}
	s.wg.Add(1)
	go s.acceptLoop(ctx)
	return s, nil
}

func Dial(ctx context.Context) (net.Conn, error) {
	return winio.DialPipeContext(ctx, PipeName())
}

func (s *Server) acceptLoop(ctx context.Context) {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
			}
			return
		}
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.wg.Add(1)
		s.mu.Unlock()
		go s.serveConn(ctx, conn)
	}
}

func (s *Server) serveConn(serverCtx context.Context, conn net.Conn) {
	defer s.wg.Done()
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
		_ = conn.Close()
	}()

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 64*1024), MaxFrameBytes)
	writer := bufio.NewWriter(conn)
	for scanner.Scan() {
		var req Request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			if writeErr := writeResponse(writer, Response{Error: "invalid control request"}); writeErr != nil {
				return
			}
			continue
		}
		if req.PluginID == "" || req.Channel == "" || len(req.Message) == 0 || !json.Valid(req.Message) {
			if err := writeResponse(writer, Response{Error: "plugin, channel and valid JSON message are required"}); err != nil {
				return
			}
			continue
		}
		result, err := s.handler(serverCtx, req.PluginID, req.Channel, req.Message)
		response := Response{Message: result}
		if err != nil {
			response = Response{Error: err.Error()}
		}
		if err := writeResponse(writer, response); err != nil {
			return
		}
		select {
		case <-serverCtx.Done():
			return
		default:
		}
	}
}

func writeResponse(writer *bufio.Writer, response Response) error {
	frame, err := json.Marshal(response)
	if err != nil {
		return err
	}
	if len(frame) > MaxFrameBytes {
		return errors.New("control response exceeds frame limit")
	}
	if _, err := writer.Write(frame); err != nil {
		return err
	}
	if err := writer.WriteByte('\n'); err != nil {
		return err
	}
	return writer.Flush()
}

func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.cancel()
	listenerErr := s.listener.Close()
	s.mu.Lock()
	for conn := range s.conns {
		_ = conn.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return listenerErr
}
