package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/adapters/codex"
	"github.com/kid0317/any-workspace-bot/internal/adapters/runner"
	"github.com/kid0317/any-workspace-bot/internal/adoption"
	"github.com/kid0317/any-workspace-bot/internal/application"
	"github.com/kid0317/any-workspace-bot/internal/attachment"
	"github.com/kid0317/any-workspace-bot/internal/channelconfig"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/conversation"
	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/enginegateway"
	"github.com/kid0317/any-workspace-bot/internal/feishu"
	"github.com/kid0317/any-workspace-bot/internal/feishuaction"
	"github.com/kid0317/any-workspace-bot/internal/history"
	"github.com/kid0317/any-workspace-bot/internal/logging"
	"github.com/kid0317/any-workspace-bot/internal/mcpbridge"
	"github.com/kid0317/any-workspace-bot/internal/output"
	"github.com/kid0317/any-workspace-bot/internal/schedule"
	"github.com/kid0317/any-workspace-bot/internal/speech"
	"github.com/kid0317/any-workspace-bot/internal/storage"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
	"github.com/kid0317/any-workspace-bot/internal/tools"
	"github.com/kid0317/any-workspace-bot/internal/worker"
)

var version = "dev"
var builtAt = "unknown"

type scheduledScriptRunner struct {
	executor schedule.ScriptExecutor
	slots    chan struct{}
}

func (r scheduledScriptRunner) Run(ctx context.Context, invocation domain.ScheduledInvocation) (domain.ScriptResult, error) {
	if r.slots != nil {
		select {
		case r.slots <- struct{}{}:
			defer func() { <-r.slots }()
		case <-ctx.Done():
			return domain.ScriptResult{}, ctx.Err()
		}
	}
	result, err := r.executor.Execute(ctx, invocation.WorkspaceDir, invocation.OSIdentity, invocation.Payload)
	return result, err
}

func main() { os.Exit(run()) }

func run() int {
	flags := flag.NewFlagSet("anybot-server", flag.ContinueOnError)
	configPath := flags.String("config", ".private/dev/config.yaml", "configuration file")
	envPath := flags.String("env-file", ".private/dev/env", "literal environment file")
	mode := flags.String("mode", "", "db-only, observe, or chat with built-in mock")
	observeFor := flags.Duration("observe-for", 0, "observation window after connection, zero means persistent")
	showVersion := flags.Bool("version", false, "print build version")
	migrationVerify := flags.Bool("migration-verify", false, "only manifest-authorized verification messages; no scheduler")
	if err := flags.Parse(os.Args[1:]); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Fprintln(os.Stdout, version)
		return 0
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "unexpected_arguments")
		return 2
	}
	cfg, err := config.Load(*configPath, *envPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration_invalid:", err)
		return 1
	}
	if *mode != "" {
		cfg.Runtime.Mode = *mode
	}
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "observe-for" {
			cfg.Runtime.ObserveFor = *observeFor
		}
	})
	if (cfg.Runtime.Mode != "db-only" && cfg.Runtime.Mode != "observe" && cfg.Runtime.Mode != "chat") || cfg.Runtime.ObserveFor < 0 || (cfg.Runtime.Mode != "observe" && cfg.Runtime.ObserveFor != 0) {
		fmt.Fprintln(os.Stderr, "runtime_options_invalid")
		return 2
	}
	manager, err := logging.New(logging.Options{Directory: cfg.Logging.Directory, Level: cfg.Logging.Level, MaxBytes: cfg.Logging.MaxBytes, RetentionFiles: cfg.Logging.RetentionFiles}, cfg.Secrets()...)
	if err != nil {
		fmt.Fprintln(os.Stderr, "logging_initialization_failed")
		return 1
	}
	logger := manager.Logger().With("version", version, "component", "server")
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	startup, startupCancel := context.WithTimeout(ctx, 10*time.Second)
	store, err := storage.Open(startup, cfg.Database)
	startupCancel()
	if err != nil {
		logger.Error("database_open_failed", "event", "database_open_failed")
		_ = manager.Close()
		return 1
	}
	var migrationManifest adoption.Manifest
	if *migrationVerify {
		migrationManifest, err = adoption.Read(cfg.Database.AdoptionManifest)
		if err != nil || cfg.Runtime.Mode != "chat" || len(migrationManifest.Cases) == 0 {
			logger.Error("migration_verify_configuration_invalid")
			store.Close()
			manager.Close()
			return 1
		}
	}
	if err = store.ValidateAdoption(ctx, *configPath, *migrationVerify); err == nil {
		err = adoption.ValidateBindings(ctx, store, cfg)
	}
	if err != nil {
		logger.Error("adoption_startup_gate_failed", "error_code", err.Error())
		store.Close()
		manager.Close()
		return 1
	}
	clients := make(map[string]*feishu.API)
	botIDs := make(map[string]string)
	var chat *worker.Manager
	var gateway *enginegateway.Gateway
	var agentConfig *channelconfig.Service
	var codexAdapter *codex.Adapter
	var claudeAdapter, antigravityAdapter *runner.Adapter
	var toolServer *mcpbridge.Server
	var maintenanceCancel context.CancelFunc
	var maintenanceDone chan struct{}
	var schedulerCancel context.CancelFunc
	var schedulerDone chan struct{}
	appByID := make(map[string]domain.App)
	scheduleRepository := schedule.Repository{DB: store.DB, MaxEnabledPerOwner: cfg.Schedule.MaxEnabledTasksPerOwner, MaxEnabledPerApp: cfg.Schedule.MaxEnabledTasksPerApp}
	store.HistorySecrets = manager.SecretValues
	store.AttachmentRetention = cfg.Attachments.Retention
	toolClients := make(map[string]feishuaction.Client)
	actions := &feishuaction.Service{Clients: toolClients, Ledger: store, ResultLedger: store, ReplayLedger: store}
	if cfg.Runtime.Mode == "chat" {
		gateway = enginegateway.New(enginegateway.NewMock(3 * time.Second))
		secret := func(p domain.Profile) (string, error) {
			value, err := config.ResolveEnvValue(*envPath, p.CredentialRef)
			if err == nil {
				manager.AddSecrets(value)
			}
			return value, err
		}
		codexAdapter = codex.New(secret, manager.SecretValues)
		codexAdapter.NativeRequestTimeout = cfg.Timeouts.NativeRequest
		codexAdapter.ModelRequestTimeout = cfg.Timeouts.ModelRequest
		claudeAdapter = runner.NewAdapter("claude", secret, manager.SecretValues)
		antigravityAdapter = runner.NewAdapter("antigravity", secret, manager.SecretValues)
		claudeAdapter.ModelRequestTimeout = cfg.Timeouts.ModelRequest
		antigravityAdapter.ModelRequestTimeout = cfg.Timeouts.ModelRequest
		claudeAdapter.NativeRequestTimeout = cfg.Timeouts.NativeRequest
		antigravityAdapter.NativeRequestTimeout = cfg.Timeouts.NativeRequest
		toolServer = mcpbridge.New("http://" + cfg.Server.Listen + "/mcp")
		claudeAdapter.SetToolServer(toolServer)
		antigravityAdapter.SetToolServer(toolServer)
		_ = gateway.Register("codex", codexAdapter)
		_ = gateway.Register("claude", claudeAdapter)
		_ = gateway.Register("antigravity", antigravityAdapter)
		agentConfig = channelconfig.New(cfg, *configPath, *envPath, store, func(ctx context.Context, p domain.Profile) error {
			if (p.ToolCatalog != "" || p.InputPolicy != "") && actions.Protector == nil {
				return errors.New("tool_result_key_unavailable_restart_required")
			}
			probe, cancel := context.WithTimeout(ctx, cfg.Timeouts.NativeRequest)
			defer cancel()
			_, err := gateway.Ready(probe, p)
			return err
		})
		cliPath, _ := os.Executable()
		cliPath = filepath.Join(filepath.Dir(cliPath), "anybot")
		absoluteConfig, _ := filepath.Abs(*configPath)
		absoluteEnv, _ := filepath.Abs(*envPath)
		workerOptions := worker.Options{
			RunLogDirectory: filepath.Join(filepath.Dir(cfg.Logging.Directory), "run-events"), Secrets: manager.SecretValues,
			MaxWorkers: cfg.Worker.MaxWorkers, QueueLimit: cfg.Worker.QueueDepth,
			UpdateInterval: time.Duration(cfg.Streaming.UpdateIntervalMS) * time.Millisecond,
			SegmentDelay:   time.Duration(cfg.Streaming.CompanionSegmentDelayMS) * time.Millisecond,
			ResolveApp:     agentConfig.ResolveApp,
			HostInstructions: func(app domain.App, in domain.Input) string {
				return channelconfig.Instructions(cliPath, absoluteConfig, absoluteEnv, in)
			},
			VoiceTimeout:  cfg.VoiceOutput.Timeout,
			RestartNotice: store.RestartNotice,
			Inputs: &attachment.Service{Repo: store, Downloaders: func(app domain.App) attachment.Downloader { return clients[app.ID] }, MaxResourceBytes: cfg.Attachments.MaxResourceBytes, MaxMessageBytes: cfg.Attachments.MaxMessageBytes, MaxItems: cfg.Attachments.MaxItems,
				ReferenceReader: func(ctx context.Context, app domain.App, id string) ([]string, error) {
					messages, err := clients[app.ID].ReadMessages(ctx, id)
					if err != nil {
						return nil, err
					}
					var snapshots []string
					for index, message := range messages {
						if message.Type == "merge_forward" {
							continue
						}
						snapshots = append(snapshots, feishu.MessageSnapshot(message.Type, message.Content))
						if len(snapshots) == 20 {
							if index < len(messages)-1 {
								snapshots = append(snapshots, "[引用最多展开20条，其余未展开]")
							}
							break
						}
					}
					return snapshots, nil
				}},
			RunTimeout: cfg.Timeouts.Run, IdleTimeout: cfg.Timeouts.Idle, SendTimeout: cfg.Timeouts.Send, StopTimeout: cfg.Timeouts.Stop,
			ToolFactory: func(ctx context.Context, app domain.App, session domain.Session, run domain.Run, batch []domain.Input) (worker.RunTools, error) {
				if session.Profile.ToolCatalog == "" {
					return nil, nil
				}
				route := feishuaction.Route{AppID: app.ID, ChatGroupID: run.ChannelID, ChannelKey: run.ChannelID,
					Reply: domain.ReplyTarget{Type: "chat_id", ID: batch[0].ChatID}, OwnerOpenID: batch[0].SenderID,
					WorkspaceDir: session.WorkspaceDir, OutboxDir: session.WorkspaceDir + "/tmp_file"}
				scheduleService := schedule.Service{Repository: scheduleRepository, Protector: actions.Protector, ScriptsEnabled: cfg.Schedule.ScriptsEnabled, Secrets: manager.SecretValues}
				historyService := history.Service{DB: store.DB, Protector: actions.Protector, Secrets: manager.SecretValues, RunLogDirectory: filepath.Join(filepath.Dir(cfg.Logging.Directory), "run-events"), LegacySources: cfg.Database.AdoptionManifest != ""}
				return tools.NewRouted(ctx, session, run, route, map[string]tools.Executor{
					"feishu":  actions.Execute,
					"history": historyService.Execute,
					"schedule": func(callCtx context.Context, actionRoute feishuaction.Route, call toolcatalog.ToolCall) (toolcatalog.ToolResult, error) {
						return scheduleService.Execute(callCtx, schedule.ToolRoute{
							Owner:      schedule.Owner{AppID: actionRoute.AppID, ChatGroupID: actionRoute.ChatGroupID, OpenID: actionRoute.OwnerOpenID},
							ChannelKey: actionRoute.ChannelKey, SessionID: call.SessionID, RunID: call.RunID,
							Binding: schedule.Binding{Profile: session.Profile, WorkspaceDir: session.WorkspaceDir, Catalog: session.Profile.ToolCatalog},
						}, call)
					},
				})
			},
		}
		if cfg.VoiceOutput.Enabled {
			key, keyErr := config.ResolveEnvValue(*envPath, cfg.VoiceOutput.CredentialRef)
			if keyErr != nil || key == "" {
				logger.Error("voice_credentials_unavailable", "error_code", "voice_credentials_unavailable")
			} else {
				manager.AddSecrets(key)
				workerOptions.Speech = &speech.Client{Key: key, Voice: cfg.VoiceOutput.Voice, FFmpeg: cfg.VoiceOutput.FFmpeg, FFprobe: cfg.VoiceOutput.FFprobe, TempRoot: filepath.Join(filepath.Dir(cfg.Logging.Directory), "speech")}
			}
		}
		if cfg.Schedule.ScriptsEnabled {
			workerOptions.Scripts = scheduledScriptRunner{executor: schedule.ScriptExecutor{Timeout: cfg.Timeouts.Run, ShellPath: cfg.Scripts.ShellPath, MaxOutputBytes: cfg.Scripts.MaxOutputBytes, OutputRoot: filepath.Join(filepath.Dir(cfg.Logging.Directory), "script-output"), Secrets: manager.SecretValues}, slots: make(chan struct{}, cfg.Scripts.MaxConcurrent)}
		}
		chat = worker.New(store, conversation.New(store, gateway), gateway, func(app domain.App) output.Client { return clients[app.ID] }, workerOptions, logger)
	}
	deps := application.Dependencies{
		Store: store, Logger: logger, LoggingHealthy: manager.Healthy,
		NewReceiver: func(app domain.App) (application.Receiver, error) {
			manager.AddSecrets(app.FeishuAppSecret)
			options := feishu.Options{ConnectTimeout: cfg.Timeouts.Connect, AutoReconnect: true}
			if chat != nil {
				options.BotOpenID = botIDs[app.ID]
				options.OnMessage = func(ctx context.Context, in domain.Input) error {
					if *migrationVerify && !migrationManifest.Allows(in) {
						return nil
					}
					return chat.Accept(ctx, app, in)
				}
			}
			return feishu.NewObserver(app, options, logger.With("app_name", app.Name, "component", "feishu"))
		},
	}
	if *migrationVerify {
		deps.AllowApp = func(app domain.App) bool { return migrationManifest.AllowsApp(app.ID) }
	}
	if chat != nil {
		deps.ConfigureApp = func(ctx context.Context, app domain.App) (domain.App, error) {
			app, err := agentConfig.ResolveApp(ctx, app, domain.Input{})
			profile := app.Profile
			if err == nil && (profile.ToolCatalog != "" || profile.InputPolicy != "") && actions.Protector == nil {
				encoded, keyErr := config.ResolveEnvValue(*envPath, "ANYBOT_TOOL_RESULT_KEY")
				key, decodeErr := base64.StdEncoding.DecodeString(encoded)
				if keyErr != nil || decodeErr != nil || len(key) != 32 {
					err = errors.New("tool_result_key_invalid")
				} else {
					actions.Protector, err = feishuaction.NewResultProtector([]feishuaction.KeyConfig{{Version: 1, Key: key}})
					store.AttachmentProtector = actions.Protector
					manager.AddSecrets(encoded)
				}
			}
			if err == nil {
				probe, cancel := context.WithTimeout(ctx, cfg.Timeouts.NativeRequest)
				_, err = gateway.Ready(probe, profile)
				cancel()
			}
			if err != nil {
				app.RuntimeError = err.Error()
				logger.Error("profile_unavailable", "app_id", app.ID, "profile_id", profile.ID, "error_code", app.RuntimeError)
			}
			return app, nil
		}
		deps.CurrentApp = func(ctx context.Context, app domain.App) domain.App {
			resolved, err := agentConfig.ResolveApp(ctx, app, domain.Input{})
			if err == nil && (resolved.Profile.ToolCatalog != "" || resolved.Profile.InputPolicy != "") && actions.Protector == nil {
				err = errors.New("tool_result_key_invalid")
			}
			if err == nil {
				_, err = gateway.Ready(ctx, resolved.Profile)
			}
			if err != nil {
				resolved.RuntimeError = err.Error()
			}
			return resolved
		}
		deps.PrepareChat = func(ctx context.Context, apps []domain.App) error {
			if _, err := gateway.Ready(ctx, enginegateway.MockProfile()); err != nil {
				return err
			}
			if err := store.RecoverInterrupted(ctx); err != nil {
				return err
			}
			if err := store.RecoverToolActions(ctx); err != nil {
				return err
			}
			if err := attachment.Recover(ctx, store); err != nil {
				return err
			}
			if err := attachment.Cleanup(ctx, store); err != nil {
				return err
			}
			if err := scheduleRepository.Recover(ctx); err != nil {
				return err
			}
			for _, app := range apps {
				manager.AddSecrets(app.FeishuAppSecret)
				api := feishu.NewAPI(app)
				probe, stopProbe := context.WithTimeout(ctx, 10*time.Second)
				id, err := api.BotOpenID(probe)
				stopProbe()
				if err != nil {
					return err
				}
				clients[app.ID], botIDs[app.ID] = api, id
				toolClients[app.ID] = api
				appByID[app.ID] = app
			}
			if *migrationVerify {
				return nil
			}
			schedulerCtx, stopScheduler := context.WithCancel(ctx)
			schedulerCancel = stopScheduler
			schedulerDone = make(chan struct{})
			scheduler := schedule.Scheduler{Store: scheduleRepository, StartupCutoff: time.Now().UTC(), TickInterval: time.Duration(cfg.Schedule.TickIntervalMS) * time.Millisecond, MisfireGrace: time.Duration(cfg.Schedule.MisfireGraceSeconds) * time.Second, MaxPromptDispatchPerTick: cfg.Schedule.MaxPromptDispatchPerTick, Dispatch: func(dispatchCtx context.Context, claimed schedule.ClaimedRun) error {
				settleFailure := func(code string) {
					finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(dispatchCtx), 10*time.Second)
					defer finishCancel()
					if completeErr := scheduleRepository.Complete(finishCtx, claimed.ID, claimed.ClaimToken, "failed", code); completeErr != nil {
						logger.Error("schedule_settle_failed", "event", "schedule_settle_failed", "task_id", claimed.TaskID, "scheduled_run_id", claimed.ID, "error_code", code)
					}
				}
				app, ok := appByID[claimed.AppID]
				if !ok {
					settleFailure("schedule_app_unavailable")
					return nil
				}
				chatType, chatID, routeErr := store.ChannelRoute(dispatchCtx, claimed.ChatGroupID)
				if routeErr != nil {
					settleFailure("schedule_channel_unavailable")
					return nil
				}
				executionProfile := claimed.Binding.Profile
				if claimed.Binding.Catalog != "" {
					executionProfile.ToolCatalog = claimed.Binding.Catalog
				}
				invocation := domain.ScheduledInvocation{ID: claimed.ID, TaskID: claimed.TaskID, ClaimToken: claimed.ClaimToken, Kind: string(claimed.Kind), Payload: claimed.Payload, Silent: claimed.Silent, ScheduledFor: claimed.ScheduledFor, AppID: claimed.AppID, ChannelID: claimed.ChatGroupID, ChatID: chatID, ChatType: chatType, OwnerOpenID: claimed.OwnerOpenID, WorkspaceDir: claimed.Binding.WorkspaceDir, OSIdentity: claimed.Binding.OSIdentity, Profile: executionProfile}
				if dispatchErr := chat.AcceptScheduled(dispatchCtx, app, invocation); dispatchErr != nil {
					settleFailure("schedule_dispatch_failed")
					logger.Error("schedule_dispatch_failed", "event", "schedule_dispatch_failed", "task_id", claimed.TaskID, "scheduled_run_id", claimed.ID)
				}
				return nil
			}}
			go func() {
				defer close(schedulerDone)
				if runErr := scheduler.Run(schedulerCtx); runErr != nil && schedulerCtx.Err() == nil {
					logger.Error("scheduler_failed", "event", "scheduler_failed", "error_code", "scheduler_failed")
					cancel()
				}
			}()
			maintenanceCtx, stop := context.WithCancel(ctx)
			maintenanceCancel = stop
			maintenanceDone = make(chan struct{})
			go func() {
				defer close(maintenanceDone)
				ticker := time.NewTicker(time.Hour)
				defer ticker.Stop()
				for {
					select {
					case <-maintenanceCtx.Done():
						return
					case <-ticker.C:
						cleanup, done := context.WithTimeout(maintenanceCtx, 30*time.Second)
						err := attachment.Cleanup(cleanup, store)
						done()
						if err != nil && maintenanceCtx.Err() == nil {
							logger.Error("attachment_cleanup_failed", "error_code", "attachment_cleanup_failed")
						}
					}
				}
			}()
			return nil
		}
		deps.StopChat = func(ctx context.Context) error {
			if schedulerCancel != nil {
				schedulerCancel()
				select {
				case <-schedulerDone:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if maintenanceCancel != nil {
				maintenanceCancel()
				select {
				case <-maintenanceDone:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if err := chat.Stop(ctx); err != nil {
				return err
			}
			for _, engine := range []interface{ Close(context.Context) error }{codexAdapter, claudeAdapter, antigravityAdapter} {
				if err := engine.Close(ctx); err != nil {
					return err
				}
			}
			return nil
		}
		deps.ChatStats = func() any { return chat.Snapshot() }
	}
	if err = store.ApplyAppChanges(ctx, func(want *storage.AppSettings) error {
		p, e := cfg.ProfileByAlias(want.ProfileAlias)
		if e != nil {
			return e
		}
		want.App.Profile = p
		return domain.ValidateApp(want.App)
	}); err != nil {
		logger.Error("app_activation_failed", "error_code", "app_activation_failed")
		_ = store.Close()
		_ = manager.Close()
		return 1
	}
	executionMode := ""
	if *migrationVerify {
		executionMode = "migration_verify"
	}
	service, err := application.New(application.Settings{Mode: cfg.Runtime.Mode, ExecutionMode: executionMode, ObserveFor: cfg.Runtime.ObserveFor, ShutdownTimeout: cfg.Timeouts.Shutdown, Version: version, BuiltAt: builtAt, Timeouts: cfg.Timeouts.Values()}, deps)
	if err != nil {
		logger.Error("runtime_options_invalid", "event", "runtime_options_invalid")
		_ = store.Close()
		_ = manager.Close()
		return 1
	}
	listener, err := net.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		logger.Error("http_listen_failed", "event", "http_listen_failed")
		_ = service.Stop(context.Background())
		_ = manager.Close()
		return 1
	}
	handler := service.Handler()
	prepare := func() bool { return chat == nil || chat.BeginMaintenance() }
	resume := func() {
		if chat != nil {
			chat.ResumeAdmission()
		}
	}
	handler = application.MaintenanceHandler(handler, application.MaintenanceToken(cfg.Database.Password), prepare, resume)
	if chat != nil {
		handler = application.RecoveryHandler(handler, application.MaintenanceToken(cfg.Database.Password), func(ctx context.Context, req application.RecoveryRequest) error {
			v, err := store.AppView(ctx, req.App)
			if err != nil {
				return err
			}
			return chat.RecoverChannel(ctx, v.App.ID, req.Channel, req.ExpectedRun)
		})
	}
	if agentConfig != nil {
		handler = agentConfig.Handler(handler, application.MaintenanceToken(cfg.Database.Password))
	}
	if toolServer != nil {
		mux := http.NewServeMux()
		mux.Handle("/mcp", toolServer.Handler())
		mux.Handle("/", handler)
		handler = mux
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
	serveErrors := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErrors <- err
			cancel()
		}
	}()
	logger.Info("server_starting", "event", "server_starting", "pid", os.Getpid(), "listen", cfg.Server.Listen, "mode", cfg.Runtime.Mode, "observe_only", cfg.Runtime.Mode != "chat", "engine_execution_enabled", cfg.Runtime.Mode == "chat")
	exitCode := 0
	if err := service.Start(ctx); err != nil {
		if ctx.Err() == nil {
			exitCode = 1
		}
	} else if !*migrationVerify && cfg.Runtime.Mode == "chat" && store.AdoptionNeedsActivation && (!service.Snapshot(ctx).Ready || store.ActivateAdoption(ctx) != nil) {
		logger.Error("adoption_activation_failed")
		exitCode = 1
	} else {
		if err := service.Wait(ctx); err != nil {
			exitCode = 1
		}
	}
	select {
	case <-serveErrors:
		logger.Error("http_serve_failed", "event", "http_serve_failed")
		exitCode = 1
	default:
	}
	cancel()
	shutdown, shutdownCancel := context.WithTimeout(context.Background(), cfg.Timeouts.Shutdown)
	defer shutdownCancel()
	logger.Info("server_stopping", "event", "server_stopping")
	if err := service.Stop(shutdown); err != nil {
		exitCode = 1
	}
	if err := server.Shutdown(shutdown); err != nil {
		_ = server.Close()
		logger.Error("http_shutdown_failed", "event", "http_shutdown_failed")
		exitCode = 1
	}
	logger.Info("server_stopped", "event", "server_stopped", "exit_code", exitCode)
	if err := manager.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "logging_shutdown_failed")
		exitCode = 1
	}
	return exitCode
}
