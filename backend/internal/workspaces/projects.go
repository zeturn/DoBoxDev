package workspaces

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"
	typed "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
)

const (
	ownerLabel = "workspaces.dobox.dev/owner"
	idLabel    = "workspaces.dobox.dev/id"
	nameField  = "workspaces.dobox.dev/name"
	container  = "workspace"
	rootPath   = "/workspace"
)

var (
	projectID   = regexp.MustCompile(`^[a-f0-9]{32}$`)
	errNotFound = errors.New("Workspace not found.")
	errNotReady = errors.New("The workspace is still starting or has been stopped.")
	errQuota    = errors.New("You have reached your workspace limit. Delete a workspace to create another.")
	errName     = errors.New("Enter a name between 1 and 60 characters.")
	errDeleting = errors.New("The workspace is being deleted.")
)

type RuntimeConfig struct {
	Namespace    string
	Image        string
	PullSecret   string
	StorageClass string
	RuntimeClass string
	Architecture string
	MaxPerUser   int
}

type Project struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	State     string    `json:"state"`
	Reason    string    `json:"reason,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type Runtime struct {
	client typed.CoreV1Interface
	rest   *rest.Config
	config RuntimeConfig
	// The workbench runs one replica. Serializing changes also makes create retries
	// and a stop racing with an open predictably reuse the same claim.
	changes sync.Mutex
}

func NewRuntime(cfg RuntimeConfig, kube *rest.Config) (*Runtime, error) {
	if cfg.Image == "" || cfg.MaxPerUser < 1 || len(validation.IsDNS1123Label(cfg.Namespace)) > 0 {
		return nil, errors.New("workspace namespace, image and quota must be configured")
	}
	client, err := typed.NewForConfig(kube)
	if err != nil {
		return nil, err
	}
	return &Runtime{client: client, rest: kube, config: cfg}, nil
}

func (r *Runtime) claims() typed.PersistentVolumeClaimInterface {
	return r.client.PersistentVolumeClaims(r.config.Namespace)
}

func (r *Runtime) pods() typed.PodInterface {
	return r.client.Pods(r.config.Namespace)
}

func projectObject(id string) string { return "dobox-" + id }

func (r *Runtime) claim(ctx context.Context, owner, id string) (*core.PersistentVolumeClaim, error) {
	if !projectID.MatchString(id) {
		return nil, errNotFound
	}
	claim, err := r.claims().Get(ctx, projectObject(id), meta.GetOptions{})
	if apierrors.IsNotFound(err) || (err == nil && (claim.Labels[ownerLabel] != owner || claim.Labels[idLabel] != id)) {
		return nil, errNotFound
	}
	return claim, err
}

func (r *Runtime) pod(ctx context.Context, claim *core.PersistentVolumeClaim) (*core.Pod, error) {
	pod, err := r.pods().Get(ctx, claim.Name, meta.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, ref := range pod.OwnerReferences {
		if ref.Kind == "PersistentVolumeClaim" && ref.UID == claim.UID && ref.Name == claim.Name {
			return pod, nil
		}
	}
	return nil, errors.New("workspace pod ownership does not match its claim")
}

func projectStatus(claim *core.PersistentVolumeClaim, pod *core.Pod) Project {
	project := Project{ID: claim.Labels[idLabel], Name: claim.Annotations[nameField], State: "stopped", CreatedAt: claim.CreationTimestamp.Time}
	switch {
	case claim.DeletionTimestamp != nil:
		project.State = "deleting"
	case pod == nil:
	case pod.DeletionTimestamp != nil:
		project.State = "stopping"
	case pod.Status.Phase == core.PodFailed || pod.Status.Phase == core.PodSucceeded:
		project.State = "stopped"
	default:
		project.State = "starting"
		for _, condition := range pod.Status.Conditions {
			if condition.Type == core.PodReady && condition.Status == core.ConditionTrue {
				project.State = "running"
				return project
			}
			if condition.Type == core.PodScheduled && condition.Status == core.ConditionFalse {
				project.Reason = "Waiting for cluster capacity."
			}
		}
		for _, status := range pod.Status.ContainerStatuses {
			if waiting := status.State.Waiting; waiting != nil && waiting.Reason != "ContainerCreating" {
				project.Reason = "Sandbox startup: " + waiting.Reason
			}
		}
	}
	return project
}

func (r *Runtime) List(ctx context.Context, owner string) ([]Project, error) {
	selector := meta.ListOptions{LabelSelector: labels.Set{ownerLabel: owner}.String()}
	claims, err := r.claims().List(ctx, selector)
	if err != nil {
		return nil, err
	}
	pods, err := r.pods().List(ctx, selector)
	if err != nil {
		return nil, err
	}
	byClaim := make(map[string]*core.Pod, len(pods.Items))
	for i := range pods.Items {
		pod := &pods.Items[i]
		for _, ref := range pod.OwnerReferences {
			if ref.Kind == "PersistentVolumeClaim" && ref.Name == pod.Name {
				byClaim[string(ref.UID)] = pod
			}
		}
	}
	projects := make([]Project, 0, len(claims.Items))
	for i := range claims.Items {
		claim := &claims.Items[i]
		projects = append(projects, projectStatus(claim, byClaim[string(claim.UID)]))
	}
	sort.Slice(projects, func(i, j int) bool { return projects[i].CreatedAt.After(projects[j].CreatedAt) })
	return projects, nil
}

func (r *Runtime) Get(ctx context.Context, owner, id string) (Project, error) {
	claim, err := r.claim(ctx, owner, id)
	if err != nil {
		return Project{}, err
	}
	pod, err := r.pod(ctx, claim)
	return projectStatus(claim, pod), err
}

func (r *Runtime) Create(ctx context.Context, owner, id, name string) (Project, error) {
	name = strings.TrimSpace(name)
	if !projectID.MatchString(id) || name == "" || utf8.RuneCountInString(name) > 60 || strings.ContainsAny(name, "\r\n\x00") {
		return Project{}, errName
	}
	r.changes.Lock()
	defer r.changes.Unlock()
	if current, err := r.claim(ctx, owner, id); err == nil {
		return r.open(ctx, current)
	} else if !errors.Is(err, errNotFound) {
		return Project{}, err
	}
	claims, err := r.claims().List(ctx, meta.ListOptions{LabelSelector: labels.Set{ownerLabel: owner}.String()})
	if err != nil {
		return Project{}, err
	}
	if len(claims.Items) >= r.config.MaxPerUser {
		return Project{}, errQuota
	}
	claim, err := r.claims().Create(ctx, &core.PersistentVolumeClaim{
		ObjectMeta: meta.ObjectMeta{
			Name: projectObject(id), Labels: map[string]string{ownerLabel: owner, idLabel: id},
			Annotations: map[string]string{nameField: name},
		},
		Spec: core.PersistentVolumeClaimSpec{
			StorageClassName: ptr.To(r.config.StorageClass),
			AccessModes:      []core.PersistentVolumeAccessMode{core.ReadWriteOnce},
			Resources:        core.VolumeResourceRequirements{Requests: core.ResourceList{core.ResourceStorage: resource.MustParse("1Gi")}},
		},
	}, meta.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return Project{}, errNotFound
	}
	if err != nil {
		return Project{}, err
	}
	return r.open(ctx, claim)
}

func (r *Runtime) Open(ctx context.Context, owner, id string) (Project, error) {
	r.changes.Lock()
	defer r.changes.Unlock()
	claim, err := r.claim(ctx, owner, id)
	if err != nil {
		return Project{}, err
	}
	return r.open(ctx, claim)
}

func (r *Runtime) open(ctx context.Context, claim *core.PersistentVolumeClaim) (Project, error) {
	if claim.DeletionTimestamp != nil {
		return Project{}, errDeleting
	}
	pod, err := r.pod(ctx, claim)
	if err != nil {
		return Project{}, err
	}
	if pod != nil && (pod.Status.Phase == core.PodFailed || pod.Status.Phase == core.PodSucceeded) {
		if err := r.removePod(ctx, pod); err != nil {
			return Project{}, err
		}
		project := projectStatus(claim, nil)
		project.State = "stopping"
		return project, nil
	}
	if pod == nil {
		pod, err = r.pods().Create(ctx, r.sandboxPod(claim), meta.CreateOptions{})
		if err != nil {
			return Project{}, fmt.Errorf("start workspace: %w", err)
		}
	}
	return projectStatus(claim, pod), nil
}

func (r *Runtime) Stop(ctx context.Context, owner, id string, deleteFiles bool) error {
	r.changes.Lock()
	defer r.changes.Unlock()
	claim, err := r.claim(ctx, owner, id)
	if err != nil {
		return err
	}
	pod, err := r.pod(ctx, claim)
	if err != nil {
		return err
	}
	if err := r.removePod(ctx, pod); err != nil {
		return err
	}
	if deleteFiles {
		return r.claims().Delete(ctx, claim.Name, meta.DeleteOptions{Preconditions: &meta.Preconditions{UID: &claim.UID}})
	}
	return nil
}

func (r *Runtime) removePod(ctx context.Context, pod *core.Pod) error {
	if pod == nil || pod.DeletionTimestamp != nil {
		return nil
	}
	err := r.pods().Delete(ctx, pod.Name, meta.DeleteOptions{Preconditions: &meta.Preconditions{UID: &pod.UID}})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

func (r *Runtime) readyPod(ctx context.Context, owner, id string) (*core.Pod, error) {
	claim, err := r.claim(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	pod, err := r.pod(ctx, claim)
	if err != nil {
		return nil, err
	}
	if projectStatus(claim, pod).State != "running" || pod.Status.Phase != core.PodRunning {
		return nil, errNotReady
	}
	return pod, nil
}

func (r *Runtime) sandboxPod(claim *core.PersistentVolumeClaim) *core.Pod {
	pod := &core.Pod{
		ObjectMeta: meta.ObjectMeta{
			Name: claim.Name, Labels: map[string]string{ownerLabel: claim.Labels[ownerLabel], idLabel: claim.Labels[idLabel], "app.kubernetes.io/name": "dobox-sandbox"},
			OwnerReferences: []meta.OwnerReference{{APIVersion: "v1", Kind: "PersistentVolumeClaim", Name: claim.Name, UID: claim.UID}},
		},
		Spec: core.PodSpec{
			AutomountServiceAccountToken: ptr.To(false), EnableServiceLinks: ptr.To(false),
			HostUsers: ptr.To(false), RestartPolicy: core.RestartPolicyAlways, TerminationGracePeriodSeconds: ptr.To(int64(3)),
			SecurityContext: &core.PodSecurityContext{
				RunAsUser: ptr.To(int64(10001)), RunAsGroup: ptr.To(int64(10001)), RunAsNonRoot: ptr.To(true), FSGroup: ptr.To(int64(10001)),
				SeccompProfile: &core.SeccompProfile{Type: core.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []core.Container{{
				Name: container, Image: r.config.Image, WorkingDir: rootPath,
				Command: []string{"/usr/bin/tini", "--", "/usr/bin/sleep", "infinity"},
				Env:     []core.EnvVar{{Name: "HOME", Value: rootPath}, {Name: "TERM", Value: "xterm-256color"}},
				SecurityContext: &core.SecurityContext{
					AllowPrivilegeEscalation: ptr.To(false), ReadOnlyRootFilesystem: ptr.To(true),
					Capabilities: &core.Capabilities{Drop: []core.Capability{"ALL"}},
				},
				Resources: core.ResourceRequirements{
					Requests: core.ResourceList{core.ResourceCPU: resource.MustParse("50m"), core.ResourceMemory: resource.MustParse("64Mi"), core.ResourceEphemeralStorage: resource.MustParse("64Mi")},
					Limits:   core.ResourceList{core.ResourceCPU: resource.MustParse("750m"), core.ResourceMemory: resource.MustParse("512Mi"), core.ResourceEphemeralStorage: resource.MustParse("256Mi")},
				},
				VolumeMounts: []core.VolumeMount{{Name: "workspace", MountPath: rootPath}, {Name: "tmp", MountPath: "/tmp"}},
			}},
			Volumes: []core.Volume{
				{Name: "workspace", VolumeSource: core.VolumeSource{PersistentVolumeClaim: &core.PersistentVolumeClaimVolumeSource{ClaimName: claim.Name}}},
				{Name: "tmp", VolumeSource: core.VolumeSource{EmptyDir: &core.EmptyDirVolumeSource{SizeLimit: ptr.To(resource.MustParse("128Mi"))}}},
			},
		},
	}
	if r.config.RuntimeClass != "" {
		pod.Spec.RuntimeClassName = &r.config.RuntimeClass
	}
	if r.config.Architecture != "" {
		pod.Spec.NodeSelector = map[string]string{"kubernetes.io/arch": r.config.Architecture}
	}
	if r.config.PullSecret != "" {
		pod.Spec.ImagePullSecrets = []core.LocalObjectReference{{Name: r.config.PullSecret}}
	}
	return pod
}
