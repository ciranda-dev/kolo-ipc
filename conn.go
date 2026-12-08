package koloipc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// Version is the version byte each side sends first.
const Version byte = 1

// Conn is a local connection that checks the version bytes before its first Read or Write.
type Conn struct {
	nc net.Conn

	turn chan struct{} // holds the right to run the handshake, so a waiting call can still watch its own ctx
	sent bool
	done bool
	err  error
}

func newConn(c net.Conn) *Conn { return &Conn{nc: c, turn: make(chan struct{}, 1)} }

// Handshake sends Version and reads the other side's version byte, once; Read and Write call it.
func (c *Conn) Handshake() error { return c.HandshakeContext(context.Background()) }

// HandshakeContext is Handshake bounded by ctx, also while another call runs the handshake. A handshake that fails,
// or that ctx ends, fails every later Read and Write, except when a deadline the caller set ends it: then the next
// call goes on where it stopped. On a file without deadlines, such as a blocking standard input, a handshake that ends
// with ctx leaves its read pending, so that input is of no further use and the program should exit.
func (c *Conn) HandshakeContext(ctx context.Context) error {
	// A free turn is taken first, so a finished handshake reports its result even when ctx has ended.
	select {
	case c.turn <- struct{}{}:
	default:
		select {
		case c.turn <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer func() { <-c.turn }()
	if c.done {
		return c.err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err := c.exchangeContext(ctx)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return err
	}
	c.done, c.err = true, err
	return err
}

func (c *Conn) exchangeContext(ctx context.Context) error {
	if ctx.Done() == nil {
		return c.exchange()
	}
	result := make(chan error, 1)
	go func() { result <- c.exchange() }()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
	}
	select {
	case err := <-result:
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return fmt.Errorf("koloipc: handshake: %w", ctx.Err())
		}
		return err
	default:
	}
	if err := c.nc.SetDeadline(time.Unix(1, 0)); err != nil {
		_ = c.nc.SetDeadline(time.Time{})
		return fmt.Errorf("koloipc: handshake: %w, and its read is still pending: %w", ctx.Err(), err)
	}
	// Clearing the deadline also drops the caller's, so a handshake that ctx ended fails even if it just finished.
	err := <-result
	_ = c.nc.SetDeadline(time.Time{})
	if err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		return fmt.Errorf("koloipc: handshake: %w", ctx.Err())
	}
	return err
}

func (c *Conn) exchange() error {
	if !c.sent {
		if _, err := c.nc.Write([]byte{Version}); err != nil {
			return fmt.Errorf("koloipc: handshake: %w", err)
		}
		c.sent = true
	}
	var b [1]byte
	if _, err := io.ReadFull(c.nc, b[:]); err != nil {
		if err == io.EOF {
			return fmt.Errorf("koloipc: handshake: the other side closed before its version byte: %w", io.ErrUnexpectedEOF)
		}
		return fmt.Errorf("koloipc: handshake: %w", err)
	}
	if b[0] != Version {
		return fmt.Errorf("%w: the other side sent %d, this side speaks %d", ErrVersion, b[0], Version)
	}
	return nil
}

// Read reads after the handshake.
func (c *Conn) Read(p []byte) (int, error) {
	if err := c.Handshake(); err != nil {
		return 0, err
	}
	return c.nc.Read(p)
}

// Write writes after the handshake.
func (c *Conn) Write(p []byte) (int, error) {
	if err := c.Handshake(); err != nil {
		return 0, err
	}
	return c.nc.Write(p)
}

// Close closes the connection.
func (c *Conn) Close() error { return c.nc.Close() }

// LocalAddr returns the local address: the socket path, the pipe name, or "pipe" for standard input and output.
func (c *Conn) LocalAddr() net.Addr { return c.nc.LocalAddr() }

// RemoteAddr returns the other side's address.
func (c *Conn) RemoteAddr() net.Addr { return c.nc.RemoteAddr() }

// SetDeadline sets the read and write deadlines; they also bound a handshake that Read or Write runs.
func (c *Conn) SetDeadline(t time.Time) error { return c.nc.SetDeadline(t) }

// SetReadDeadline sets the read deadline.
func (c *Conn) SetReadDeadline(t time.Time) error { return c.nc.SetReadDeadline(t) }

// SetWriteDeadline sets the write deadline.
func (c *Conn) SetWriteDeadline(t time.Time) error { return c.nc.SetWriteDeadline(t) }
