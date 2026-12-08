package koloipc

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Command starts cmd with a connection over its standard input and output. cmd.Stdin and cmd.Stdout must be nil;
// the caller still calls cmd.Wait, after closing the connection. The handshake runs on the first Read or Write, or
// call HandshakeContext.
func Command(cmd *exec.Cmd) (*Conn, error) {
	if cmd.Stdin != nil || cmd.Stdout != nil {
		return nil, errors.New("koloipc: command: Stdin or Stdout already set")
	}
	parentOut, childIn, err := pipe(false)
	if err != nil {
		return nil, fmt.Errorf("koloipc: command: %w", err)
	}
	parentIn, childOut, err := pipe(true)
	if err != nil {
		childIn.Close()
		parentOut.Close()
		return nil, fmt.Errorf("koloipc: command: %w", err)
	}
	cmd.Stdin, cmd.Stdout = childIn, childOut
	err = cmd.Start()
	childIn.Close()
	childOut.Close()
	if err != nil {
		parentIn.Close()
		parentOut.Close()
		return nil, fmt.Errorf("koloipc: command: %w", err)
	}
	return newConn(&pipeConn{r: parentIn, w: parentOut}), nil
}

// Stdio returns the connection to the parent process over standard input and output, the same one on every call. The
// program then writes nothing else to standard output; logs go to standard error.
func Stdio() *Conn { return stdio() }

var stdio = sync.OnceValue(func() *Conn { return newConn(&pipeConn{r: os.Stdin, w: os.Stdout}) })

type pipeConn struct {
	r, w *os.File
}

func (p *pipeConn) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *pipeConn) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pipeConn) Close() error                { return errors.Join(p.w.Close(), p.r.Close()) }
func (p *pipeConn) LocalAddr() net.Addr         { return pipeAddr{} }
func (p *pipeConn) RemoteAddr() net.Addr        { return pipeAddr{} }

func (p *pipeConn) SetDeadline(t time.Time) error {
	return errors.Join(p.r.SetReadDeadline(t), p.w.SetWriteDeadline(t))
}

func (p *pipeConn) SetReadDeadline(t time.Time) error  { return p.r.SetReadDeadline(t) }
func (p *pipeConn) SetWriteDeadline(t time.Time) error { return p.w.SetWriteDeadline(t) }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }
