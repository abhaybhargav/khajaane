package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/bcrypt"
)

func main() {
	syscall.Umask(0077)
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

var version = "dev"

func run(args []string) error {
	usage := errors.New("usage: khajaane serve CONFIG | khajaane mcp SOCKET | khajaane call SOCKET OPERATION [JSON_OBJECT|-] | khajaane audit STATE | khajaane password-hash | khajaane --version")
	if len(args) == 1 {
		switch args[0] {
		case "password-hash":
			password, err := readBounded(os.Stdin, 74)
			if err != nil {
				return errors.New("could not read admin password")
			}
			password = bytes.TrimSuffix(bytes.TrimSuffix(password, []byte("\n")), []byte("\r"))
			if len(password) < 12 || len(password) > 72 {
				return errors.New("admin password must be 12 to 72 bytes")
			}
			hash, err := bcrypt.GenerateFromPassword(password, 12)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(os.Stdout, string(hash))
			return err
		case "--version":
			fmt.Fprintln(os.Stdout, "khajaane "+version)
			return nil
		case "-h", "--help":
			fmt.Fprintln(os.Stdout, usage)
			return nil
		}
	}
	if len(args) < 2 {
		return usage
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	switch args[0] {
	case "serve":
		if len(args) != 2 {
			return usage
		}
		cfg, err := loadConfig(args[1])
		if err != nil {
			return err
		}
		return serve(ctx, cfg)
	case "audit":
		if len(args) != 2 {
			return usage
		}
		return readAudit(args[1], os.Stdout)
	case "mcp":
		if len(args) != 2 {
			return usage
		}
		client := localClient(args[1])
		defer client.CloseIdleConnections()
		server := mcp.NewServer(&mcp.Implementation{Name: "khajaane", Version: version}, nil)
		registerTool(server, client)
		return server.Run(ctx, &mcp.StdioTransport{})
	case "call":
		if len(args) < 3 || len(args) > 4 {
			return usage
		}
		in := input{Operation: args[2]}
		if len(args) == 4 {
			body := []byte(args[3])
			if args[3] == "-" {
				var err error
				body, err = readBounded(os.Stdin, maxPayload)
				if err != nil {
					return errors.New("could not read JSON body from stdin")
				}
			}
			if err := decode(bytes.NewReader(body), &in.Body, false); err != nil || in.Body == nil {
				return errors.New("expected a JSON object")
			}
		}
		client := localClient(args[1])
		defer client.CloseIdleConnections()
		out, err := call(ctx, client, in)
		if err != nil {
			return err
		}
		if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
			return err
		}
		if out.Error != "" {
			return errors.New("broker call failed")
		}
		return nil
	default:
		return usage
	}
}

func registerTool(server *mcp.Server, client *http.Client) {
	server.AddTool(&mcp.Tool{
		Name:        "broker_call",
		Description: "Call a configured upstream operation using its name and optional JSON body.",
		InputSchema: json.RawMessage(`{
    "type": "object",
    "properties": {
      "operation": {"type": "string", "description": "Configured operation name"},
      "body": {"type": "object", "description": "Optional JSON request object"}
    },
    "required": ["operation"],
    "additionalProperties": false
  }`),
	}, func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in input
		if len(request.Params.Arguments) > maxPayload ||
			decode(bytes.NewReader(request.Params.Arguments), &in, true) != nil ||
			!identifier.MatchString(in.Operation) {
			out := &mcp.CallToolResult{}
			out.SetError(errors.New("invalid or oversized tool arguments"))
			return out, nil
		}
		response, err := call(ctx, client, in)
		if err != nil {
			out := &mcp.CallToolResult{}
			out.SetError(err)
			return out, nil
		}
		raw, err := json.Marshal(response)
		if err != nil {
			return nil, err
		}
		return &mcp.CallToolResult{
			IsError:           response.Error != "",
			StructuredContent: json.RawMessage(raw),
			Content:           []mcp.Content{&mcp.TextContent{Text: string(raw)}},
		}, nil
	})
}

func serve(ctx context.Context, cfg config) error {
	var db *bolt.DB
	if !cfg.DisableAudit {
		state, err := bolt.Open(cfg.State, 0600, &bolt.Options{Timeout: time.Second})
		if err != nil {
			return fmt.Errorf("open audit state: %w", err)
		}
		db = state
		defer db.Close()
	}
	b := &broker{config: cfg, db: db, vault: externalClient(), upstream: externalClient(), slots: make(chan struct{}, 32)}
	defer b.vault.CloseIdleConnections()
	defer b.upstream.CloseIdleConnections()
	type endpoint struct {
		server   *http.Server
		listener net.Listener
	}
	endpoints := make([]endpoint, 0, len(cfg.Roles))
	for name, role := range cfg.Roles {
		listener, err := net.Listen("unix", role.Socket)
		if err != nil {
			return fmt.Errorf("bind broker socket for %s: %w", name, err)
		}
		defer listener.Close()
		if role.SocketGroup != nil {
			if err := os.Chown(role.Socket, -1, *role.SocketGroup); err != nil {
				return fmt.Errorf("set socket group: %w", err)
			}
			if err := os.Chmod(role.Socket, 0660); err != nil {
				return fmt.Errorf("set socket mode: %w", err)
			}
		}
		auth := &appRoleAuth{config: *role.VaultAppRole}
		allowed := make(map[string]bool, len(role.Operations))
		for _, op := range role.Operations {
			allowed[op] = true
		}
		mux := http.NewServeMux()
		mux.HandleFunc("POST /v1/call", func(w http.ResponseWriter, r *http.Request) {
			b.serve(w, r, name, auth, allowed)
		})
		server := &http.Server{
			Handler: mux, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
			WriteTimeout: 35 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
			ErrorLog:    log.New(io.Discard, "", 0),
			BaseContext: func(net.Listener) context.Context { return ctx },
		}
		endpoints = append(endpoints, endpoint{server, listener})
	}
	if cfg.DashboardAddress != "" {
		auth, err := newDashboardAuth(cfg.DashboardAuth)
		if err != nil {
			return fmt.Errorf("configure dashboard authentication: %w", err)
		}
		listener, err := net.Listen("tcp", cfg.DashboardAddress)
		if err != nil {
			return fmt.Errorf("bind operator dashboard: %w", err)
		}
		defer listener.Close()
		endpoints = append(endpoints, endpoint{&http.Server{
			Handler: b.dashboard(auth), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
			WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
		}, listener})
	}
	done := make(chan error, len(endpoints))
	for _, e := range endpoints {
		go func() { done <- e.server.Serve(e.listener) }()
	}
	var serveErr error
	select {
	case serveErr = <-done:
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for _, e := range endpoints {
		serveErr = errors.Join(serveErr, e.server.Shutdown(shutdown))
	}
	return serveErr
}

func localClient(socket string) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			},
		},
		Timeout:       35 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func call(ctx context.Context, client *http.Client, in input) (result, error) {
	var out result
	data, err := json.Marshal(in)
	if err != nil || len(data) > maxPayload {
		return out, errors.New("invalid or oversized broker request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://broker/v1/call", bytes.NewReader(data))
	if err != nil {
		return out, errors.New("invalid broker request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return out, errors.New("broker unavailable")
	}
	defer resp.Body.Close()
	raw, err := readBounded(resp.Body, 6*maxPayload+4096)
	if err != nil {
		return out, errors.New("broker response unavailable")
	}
	if err := decode(bytes.NewReader(raw), &out, true); err != nil {
		return result{}, errors.New("invalid broker response")
	}
	return out, nil
}
