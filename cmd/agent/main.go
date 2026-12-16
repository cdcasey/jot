package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/chris/jot/config"
	"github.com/chris/jot/internal/agent"
	"github.com/chris/jot/internal/db"
	"github.com/chris/jot/internal/discord"
	"github.com/chris/jot/internal/llm"
	"github.com/chris/jot/internal/scheduler"
	"github.com/chris/jot/internal/watch"
	"github.com/chris/jot/internal/web"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}

	cfg := config.Load()

	database, err := db.Open(cfg.DatabasePath)
	if err != nil {
		log.Fatalf("failed to open database: %v", err)
	}
	defer database.Close()

	client, err := llm.NewClient(llm.ProviderConfig{
		Provider:    cfg.LLMProvider,
		APIKey:      cfg.LLMAPIKey,
		AuthToken:   cfg.LLMAuthToken,
		Model:       cfg.LLMModel,
		BaseURL:     cfg.LLMBaseURL,
		Temperature: cfg.LLMTemperature,
	})
	if err != nil {
		log.Fatalf("failed to create LLM client: %v", err)
	}

	ag := agent.New(database, client, cfg.MaxContextTokens)

	wr := watch.NewRunner(database, client)
	ag.SetWatchRunner(wr)

	// Embedded web UI: started only when WEB_PORT is set, sharing the DB handle.
	// Runs in both CLI and bot modes.
	startWebServer(cfg, database)

	// If Discord token is set, run as bot
	if cfg.DiscordToken != "" {
		runBot(cfg, database, ag, wr)
		return
	}

	// Otherwise, CLI mode
	runCLI(ag)
}

// startWebServer launches the embedded web UI in a background goroutine when
// WEB_ADDR or WEB_PORT is set. WEB_ADDR is the bind host (e.g. a Tailscale IP);
// WEB_PORT is the port. An omitted address defaults to loopback (127.0.0.1) and
// an omitted port defaults to 8080. There is no application-level auth; access
// control is delegated to the network layer (e.g. Tailscale ACLs), so binding to
// a tailnet interface restricts reach to your tailnet.
func startWebServer(cfg *config.Config, database *db.DB) {
	if !cfg.WebEnabled() {
		return
	}
	srv, err := web.New(database)
	if err != nil {
		log.Fatalf("failed to init web server: %v", err)
	}
	addr := cfg.WebBindAddr()
	go func() {
		log.Printf("web UI listening on http://%s", addr)
		if err := http.ListenAndServe(addr, srv.Handler()); err != nil {
			log.Printf("web server stopped: %v", err)
		}
	}()
}

// healthcheck GETs /healthz on the local web listener and returns a process
// exit code. It exists for the Docker HEALTHCHECK: the distroless runtime image
// has no shell, curl, or wget. It reads WEB_ADDR/WEB_PORT straight from the
// environment (not config.Load) so a probe never touches .env or config.yaml.
func healthcheck() int {
	c := &config.Config{WebAddr: os.Getenv("WEB_ADDR"), WebPort: os.Getenv("WEB_PORT")}
	host, port, err := net.SplitHostPort(c.WebBindAddr())
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		return 1
	}
	// A wildcard bind is reachable on loopback; dialing 0.0.0.0 is not portable.
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck:", err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "healthcheck: status", resp.StatusCode)
		return 1
	}
	return 0
}

func runCLI(ag *agent.Agent) {
	ctx := context.Background()
	scanner := bufio.NewScanner(os.Stdin)

	// Check if stdin is a pipe (non-interactive)
	stat, _ := os.Stdin.Stat()
	isPipe := (stat.Mode() & os.ModeCharDevice) == 0

	if !isPipe {
		fmt.Print("jot> ")
	}

	for scanner.Scan() {
		input := strings.TrimSpace(scanner.Text())
		if input == "" {
			if !isPipe {
				fmt.Print("jot> ")
			}
			continue
		}
		if input == "exit" || input == "quit" {
			break
		}

		reply, _, err := ag.Run(ctx, nil, input)
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
		} else {
			fmt.Println(reply)
		}

		if isPipe {
			break
		}
		fmt.Print("jot> ")
	}
}

func runBot(cfg *config.Config, database *db.DB, ag *agent.Agent, wr *watch.Runner) {
	bot, err := discord.NewBot(cfg.DiscordToken, ag, database)
	if err != nil {
		log.Fatalf("failed to start Discord bot: %v", err)
	}
	defer bot.Close()

	if cfg.DiscordUserID != "" {
		if err := database.SetNote("discord_user_id", cfg.DiscordUserID); err != nil {
			log.Printf("warning: failed to seed discord_user_id note: %v", err)
		}
	}

	sched := scheduler.New(database, ag, cfg.DiscordWebhook, bot.SendDM, wr)
	sched.SeedDefaultSchedule(cfg.CheckInCron)
	sched.Start()
	defer sched.Stop()

	log.Println("bot is running. Press Ctrl+C to exit.")
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	log.Println("shutting down.")
}
