package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"docode/internal/workspaces"

	"k8s.io/client-go/rest"
)

func main() {
	ctx, terminate := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer terminate()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

func setting(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func run(ctx context.Context) error {
	dist := setting("WORKSPACES_UI_DIR", "/app/ui")
	if _, err := os.Stat(filepath.Join(dist, "index.html")); err != nil {
		return err
	}
	max, err := strconv.Atoi(setting("WORKSPACES_MAX_PER_USER", "3"))
	if err != nil {
		return err
	}
	kube, err := rest.InClusterConfig()
	if err != nil {
		return err
	}
	kube.UserAgent = "dobox-workspaces"
	runtime, err := workspaces.NewRuntime(workspaces.RuntimeConfig{
		Namespace: os.Getenv("WORKSPACES_SANDBOX_NAMESPACE"), Image: os.Getenv("WORKSPACES_SANDBOX_IMAGE"),
		PullSecret: os.Getenv("WORKSPACES_IMAGE_PULL_SECRET"), StorageClass: setting("WORKSPACES_STORAGE_CLASS", "local-path"),
		RuntimeClass: os.Getenv("WORKSPACES_RUNTIME_CLASS"), Architecture: os.Getenv("WORKSPACES_SANDBOX_ARCH"), MaxPerUser: max,
	}, kube)
	if err != nil {
		return err
	}
	discovery, cancel := context.WithTimeout(ctx, 15*time.Second)
	auth, err := workspaces.NewAuth(discovery, workspaces.AuthConfig{
		Issuer: os.Getenv("WORKSPACES_ISSUER"), Origin: os.Getenv("WORKSPACES_ORIGIN"),
		BackendURL: os.Getenv("WORKSPACES_OIDC_BACKEND"),
		ClientID:   os.Getenv("WORKSPACES_CLIENT_ID"), ClientSecret: os.Getenv("WORKSPACES_CLIENT_SECRET"),
		SessionKey: os.Getenv("WORKSPACES_SESSION_KEY"), Refresh: os.Getenv("WORKSPACES_OIDC_REFRESH") == "true",
	})
	cancel()
	if err != nil {
		return err
	}
	maxActive, err := strconv.Atoi(setting("WORKSPACES_DOCODE_MAX_ACTIVE", "3"))
	if err != nil || maxActive < 1 {
		return errors.New("invalid WORKSPACES_DOCODE_MAX_ACTIVE")
	}
	maxSeconds, err := strconv.Atoi(setting("WORKSPACES_DOCODE_MAX_SECONDS", "1200"))
	if err != nil || maxSeconds < 1 {
		return errors.New("invalid WORKSPACES_DOCODE_MAX_SECONDS")
	}
	docode, err := workspaces.NewDoCode(workspaces.DoCodeConfig{
		URL: os.Getenv("WORKSPACES_DOCODE_URL"), ServiceToken: os.Getenv("WORKSPACES_DOCODE_TOKEN"),
		ModelURL: os.Getenv("WORKSPACES_MODEL_URL"), ModelResource: os.Getenv("WORKSPACES_MODEL_RESOURCE"),
		ConnectURL: os.Getenv("WORKSPACES_MODEL_CONNECT_URL"), MaxActive: maxActive, MaxSeconds: maxSeconds,
	}, auth, runtime)
	if err != nil {
		return err
	}
	folders, err := workspaces.NewObjectary(workspaces.ObjectaryConfig{
		URL: os.Getenv("WORKSPACES_OBJECTARY_URL"), Resource: os.Getenv("WORKSPACES_OBJECTARY_RESOURCE"),
	}, auth, runtime)
	if err != nil {
		return err
	}
	office := os.Getenv("WORKSPACES_OFFICE_ORIGIN")
	if office != "" && !workspaces.ValidOrigin(office) {
		return errors.New("invalid WORKSPACES_OFFICE_ORIGIN")
	}
	products := workspaces.Products{Office: office}
	if apps := os.Getenv("WORKSPACES_APPS"); apps != "" {
		var list []json.RawMessage
		if json.Unmarshal([]byte(apps), &list) != nil {
			return errors.New("WORKSPACES_APPS must be a JSON array")
		}
		products.Apps = json.RawMessage(apps)
	}
	server := &http.Server{
		Addr: ":" + setting("PORT", "8080"), Handler: workspaces.HandlerWithObjectary(auth, runtime, dist, products, docode, folders),
		ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: 75 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	internal := &http.Server{
		Addr: setting("WORKSPACES_INTERNAL_ADDR", ":8081"), Handler: docode.InternalHandler(),
		ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: 75 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	ended := make(chan error, 2)
	if docode != nil {
		go func() { ended <- internal.ListenAndServe() }()
		defer internal.Close()
	}
	go func() { ended <- server.ListenAndServe() }()
	log.Printf("DoBox Workspaces listening on %s", server.Addr)
	select {
	case err = <-ended:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		return server.Shutdown(shutdown)
	}
}
