package pluginsdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	MaxMessageBytes    = 16 << 20
	maxHeaderLineBytes = 8192
)

// RPCCodeUnsupportedHost identifies a plugin operation that cannot run on the
// current host platform. The daemon replaces the plugin-provided message with
// core-authored compatibility guidance.
const RPCCodeUnsupportedHost = -32001

var (
	ErrDisconnected           = errors.New("plugin disconnected; interrupted mutations must be reconciled, not replayed")
	ErrCancelUnacknowledged   = errors.New("plugin did not acknowledge operation cancellation")
	operationCancelAckTimeout = 30 * time.Second
)

type Handler func(context.Context, string, json.RawMessage) (any, error)
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return e.Message }

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      uint64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

func readFrame(r *bufio.Reader) ([]byte, error) {
	length := -1
	headerTerminated := false
	for range 32 {
		rawLine, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) || len(rawLine) > maxHeaderLineBytes {
			return nil, errors.New("oversized frame header")
		}
		if err != nil {
			return nil, err
		}
		line := strings.TrimRight(string(rawLine), "\r\n")
		if line == "" {
			headerTerminated = true
			break
		}
		length, err = parseHeaderLine(line, length)
		if err != nil {
			return nil, err
		}
	}
	if !headerTerminated {
		return nil, errors.New("unterminated frame header")
	}
	if length < 0 || length > MaxMessageBytes {
		return nil, errors.New("invalid frame length")
	}
	b := make([]byte, length)
	_, err := io.ReadFull(r, b)
	return b, err
}

func parseHeaderLine(line string, currentLength int) (int, error) {
	parts := strings.SplitN(line, ":", 2)
	if len(parts) != 2 {
		return currentLength, errors.New("invalid frame header")
	}
	if !strings.EqualFold(parts[0], "Content-Length") {
		return currentLength, nil
	}
	if currentLength != -1 {
		return currentLength, errors.New("duplicate content length")
	}
	return strconv.Atoi(strings.TrimSpace(parts[1]))
}

func writeFrame(w io.Writer, m message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(b) > MaxMessageBytes {
		return errors.New("message too large")
	}
	_, err = fmt.Fprintf(w, "Content-Length: %d\r\n\r\n", len(b))
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

type Client struct {
	writer       io.Writer
	mu           sync.Mutex
	pending      map[uint64]chan message
	operations   map[string]context.CancelFunc
	next         atomic.Uint64
	done         chan struct{}
	once         sync.Once
	writeMu      sync.Mutex
	Notification func(string, json.RawMessage)
	handler      Handler
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	readErr      error
}

func NewClient(r io.Reader, w io.Writer) *Client { return NewClientWithNotifications(r, w, nil) }
func NewClientWithNotifications(r io.Reader, w io.Writer, n func(string, json.RawMessage)) *Client {
	return NewClientWithHandler(r, w, nil, n)
}

// NewClientWithHandler is a bidirectional peer. Incoming requests run concurrently
// so a handler may call the opposite peer without blocking the frame reader.
func NewClientWithHandler(r io.Reader, w io.Writer, h Handler, n func(string, json.RawMessage)) *Client {
	return newPeer(context.Background(), r, w, h, n)
}

func newPeer(ctx context.Context, r io.Reader, w io.Writer, h Handler, n func(string, json.RawMessage)) *Client {
	lifetime, cancel := context.WithCancel(ctx)
	c := &Client{
		writer:       w,
		pending:      map[uint64]chan message{},
		operations:   map[string]context.CancelFunc{},
		done:         make(chan struct{}),
		Notification: n,
		handler:      h,
		cancel:       cancel,
	}
	go c.read(lifetime, r)
	go func() {
		select {
		case <-ctx.Done():
			_ = c.Close()
		case <-c.done:
		}
	}()
	return c
}

func (c *Client) Done() <-chan struct{} { return c.done }

// Wait blocks until the client disconnects and all active request/notification handlers finish.
func (c *Client) Wait() {
	<-c.done
	c.wg.Wait()
}

// Err returns the transport error that caused the client reader to stop, if any.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readErr
}

func (c *Client) Close() error {
	c.once.Do(func() { c.cancel(); c.mu.Lock(); close(c.done); c.mu.Unlock() })
	return nil
}

func (c *Client) fail(err error) { c.mu.Lock(); c.readErr = err; c.mu.Unlock(); _ = c.Close() }

func (c *Client) read(lifetime context.Context, r io.Reader) {
	br := bufio.NewReaderSize(r, maxHeaderLineBytes+1)
	for {
		b, err := readFrame(br)
		if err != nil {
			c.fail(err)
			return
		}
		var m message
		if err = json.Unmarshal(b, &m); err != nil || m.JSONRPC != "2.0" {
			if err == nil {
				err = errors.New("invalid JSON-RPC version")
			}
			c.fail(err)
			return
		}
		if m.Method != "" {
			c.receiveRequest(lifetime, m)
			continue
		}
		c.deliverResponse(m)
	}
}

func (c *Client) deliverResponse(m message) {
	c.mu.Lock()
	ch := c.pending[m.ID]
	c.mu.Unlock()
	if ch != nil {
		select {
		case ch <- m:
		default:
		}
	}
}

type peerKey struct{}

// CallCore calls a core service from a plugin handler on the existing transport.
// The host permits only its explicit core-service allowlist, not arbitrary daemon APIs.
func CallCore(ctx context.Context, method string, input, result any) error {
	peer, _ := ctx.Value(peerKey{}).(*Client)
	if peer == nil {
		return errors.New("no core peer in context")
	}
	return peer.Call(ctx, method, input, result)
}

func (c *Client) receiveRequest(lifetime context.Context, m message) {
	if !c.tryAcquireHandlerSlot() {
		return
	}
	var op struct {
		OperationID string `json:"operationId"`
	}
	_ = json.Unmarshal(m.Params, &op)
	if m.Method == "cancel" && m.ID == 0 {
		c.cancelOperation(op.OperationID)
		c.wg.Done()
		return
	}
	if m.ID == 0 && c.Notification != nil {
		notify := c.Notification
		go func() {
			defer c.wg.Done()
			notify(m.Method, m.Params)
		}()
		return
	}
	ctx, cancel := c.newHandlerContext(lifetime)
	if !c.registerOperation(op.OperationID, cancel, m.ID) {
		cancel()
		c.wg.Done()
		return
	}
	go c.runHandler(ctx, cancel, op.OperationID, m)
}

func (c *Client) tryAcquireHandlerSlot() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.done:
		return false
	default:
		c.wg.Add(1)
		return true
	}
}

func (c *Client) cancelOperation(operationID string) {
	c.mu.Lock()
	cancel := c.operations[operationID]
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *Client) newHandlerContext(lifetime context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(lifetime)
	ctx = context.WithValue(ctx, peerKey{}, c)
	ctx = context.WithValue(ctx, progressKey{}, func(p Progress) error { return c.Notify("progress", p) })
	return ctx, cancel
}

func (c *Client) registerOperation(operationID string, cancel context.CancelFunc, id uint64) bool {
	if operationID == "" {
		return true
	}
	c.mu.Lock()
	_, exists := c.operations[operationID]
	if !exists {
		c.operations[operationID] = cancel
	}
	c.mu.Unlock()
	if exists {
		if id != 0 {
			_ = c.send(message{JSONRPC: "2.0", ID: id, Error: &RPCError{-32602, "duplicate active operation ID"}})
		}
		return false
	}
	return true
}

func (c *Client) runHandler(ctx context.Context, cancel context.CancelFunc, operationID string, m message) {
	defer c.wg.Done()
	defer cancel()
	if operationID != "" {
		defer func() {
			c.mu.Lock()
			delete(c.operations, operationID)
			c.mu.Unlock()
		}()
	}
	value, err := c.invokeHandler(ctx, m.Method, m.Params)
	if m.ID == 0 {
		return
	}
	if sendErr := c.send(buildRPCResponse(m.ID, value, err)); sendErr != nil {
		c.fail(sendErr)
	}
}

func (c *Client) invokeHandler(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if c.handler == nil {
		return nil, &RPCError{-32601, "method not found"}
	}
	return c.handler(ctx, method, params)
}

func buildRPCResponse(id uint64, value any, err error) message {
	out := message{JSONRPC: "2.0", ID: id}
	if err != nil {
		if typed, ok := errors.AsType[*RPCError](err); ok {
			out.Error = typed
			return out
		}
		out.Error = &RPCError{-32000, err.Error()}
		return out
	}
	raw, marshalErr := json.Marshal(value)
	if marshalErr != nil {
		out.Error = &RPCError{-32603, marshalErr.Error()}
		return out
	}
	out.Result = raw
	return out
}

func (c *Client) send(m message) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return writeFrame(c.writer, m)
}

func (c *Client) Notify(method string, input any) error {
	p, err := json.Marshal(input)
	if err != nil {
		return err
	}
	return c.send(message{JSONRPC: "2.0", Method: method, Params: p})
}

func (c *Client) Call(ctx context.Context, method string, input, result any) error {
	p, err := json.Marshal(input)
	if err != nil {
		return err
	}
	id := c.next.Add(1)
	ch := make(chan message, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()
	select {
	case <-c.done:
		return ErrDisconnected
	default:
	}
	if err := c.send(message{JSONRPC: "2.0", ID: id, Method: method, Params: p}); err != nil {
		return fmt.Errorf("%w: %v", ErrDisconnected, err)
	}
	return c.awaitCallResponse(ctx, p, ch, result)
}

func (c *Client) awaitCallResponse(ctx context.Context, params []byte, ch <-chan message, result any) error {
	select {
	case <-ctx.Done():
		return c.handleCanceledCall(ctx, params, ch)
	case <-c.done:
		return ErrDisconnected
	case m := <-ch:
		if m.Error != nil {
			return m.Error
		}
		if result != nil {
			return json.Unmarshal(m.Result, result)
		}
		return nil
	}
}

func (c *Client) handleCanceledCall(ctx context.Context, params []byte, ch <-chan message) error {
	var op struct {
		OperationID string `json:"operationId"`
	}
	_ = json.Unmarshal(params, &op)
	if op.OperationID == "" {
		return ctx.Err()
	}
	if err := c.Notify("cancel", map[string]string{"operationId": op.OperationID}); err != nil {
		return fmt.Errorf("%w: cancellation notification could not be sent", ErrCancelUnacknowledged)
	}
	timer := time.NewTimer(operationCancelAckTimeout)
	defer timer.Stop()
	select {
	case <-ch:
		return ctx.Err()
	case <-c.done:
		return ErrDisconnected
	case <-timer.C:
		return ErrCancelUnacknowledged
	}
}

type progressKey struct{}

func ReportProgress(ctx context.Context, p Progress) error {
	fn, _ := ctx.Value(progressKey{}).(func(Progress) error)
	if fn == nil {
		return errors.New("no progress channel")
	}
	return fn(p)
}

func Serve(ctx context.Context, r io.Reader, w io.Writer, h Handler) error {
	c := newPeer(ctx, r, w, h, nil)
	c.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	err := c.Err()
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
