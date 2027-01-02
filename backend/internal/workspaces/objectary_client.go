package workspaces

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	objectaryRead     = "objectary.files.read"
	objectaryWrite    = "objectary.files.write"
	objectaryPageSize = 200
)

type ObjectaryConfig struct{ URL, Resource string }

type objectaryClient struct {
	url, resource string
	auth          *Auth
	http          *http.Client
}

type objectaryNode struct {
	ID      string      `json:"nodeId"`
	Parent  string      `json:"parentId"`
	Type    string      `json:"type"`
	Name    string      `json:"name"`
	Key     string      `json:"key,omitempty"`
	Version json.Number `json:"currentVersionId,omitempty"`
	Size    int64       `json:"size"`
	Trashed bool        `json:"isTrashed"`
}

type objectaryPage struct {
	Items []objectaryNode `json:"items"`
	Total int             `json:"total"`
	Page  int             `json:"page"`
	Size  int             `json:"pageSize"`
}

var (
	errObjectaryUnavailable = operationError{503, "Objectary is temporarily unavailable."}
	errObjectaryDisabled    = operationError{404, "Objectary folders are disabled."}
	errObjectaryLimit       = operationError{422, "An Objectary folder supports up to 2,000 files, 50 MiB per file and 300 MiB total."}
	errObjectaryName        = operationError{422, "Objectary returned an unsafe or duplicate file or folder name."}
	errObjectaryConflict    = operationError{409, "Objectary has a different version of this file. Keep your local copy and resolve the conflict before saving."}
	errFolderMissing        = operationError{404, "Connected folder not found."}
	errObjectaryLocal       = operationError{409, "The connected folder has local changes. Confirm discard to disconnect it."}
)

func newObjectaryClient(cfg ObjectaryConfig, auth *Auth) (*objectaryClient, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || cfg.Resource == "" {
		return nil, errors.New("Configure WORKSPACES_OBJECTARY_URL and WORKSPACES_OBJECTARY_RESOURCE together with an HTTP or HTTPS service URL.")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{Transport: transport, Timeout: 2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &objectaryClient{strings.TrimRight(cfg.URL, "/") + "/api/v1", cfg.Resource, auth, client}, nil
}

func (c *objectaryClient) token(ctx context.Context, source tokenSource, scope string) (string, error) {
	subject := source.token(ctx, time.Minute)
	if subject.value == "" {
		return "", operationError{403, "Objectary authorization is unavailable. Check your sign-in."}
	}
	token, err := c.auth.exchange(ctx, subject.value, scope, c.resource)
	if errors.Is(err, errConnect) {
		return "", operationError{403, "Authorize Objectary for your BasaltPass account and try again."}
	}
	if err != nil {
		return "", errObjectaryUnavailable
	}
	return token.value, nil
}

func (c *objectaryClient) request(ctx context.Context, token, method, endpoint string, body io.Reader, contentType, version string, length int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.url+endpoint, body)
	if err != nil {
		return nil, errObjectaryUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if version != "" {
		req.Header.Set("If-Match", `"`+version+`"`)
	}
	if length != 0 {
		req.ContentLength = length
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, errObjectaryUnavailable
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	_ = resp.Body.Close()
	switch resp.StatusCode {
	case 401, 403:
		return nil, operationError{403, "Objectary denied access to the folder or file."}
	case 404:
		return nil, operationError{404, "The Objectary folder or file is no longer available."}
	case 409, 412:
		return nil, errObjectaryConflict
	default:
		return nil, errObjectaryUnavailable
	}
}

func readObjectaryJSON(resp *http.Response, out any) error {
	defer resp.Body.Close()
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, out) != nil {
		return errObjectaryUnavailable
	}
	return nil
}

func validObjectaryID(id string) bool {
	return id != "" && id != "." && id != ".." && len(id) <= 256 && !strings.ContainsAny(id, "/\\") &&
		strings.IndexFunc(id, unicode.IsControl) < 0
}

func validObjectaryVersion(id string) bool {
	return validObjectaryID(id) && !strings.ContainsAny(id, "\" ")
}

func (c *objectaryClient) children(ctx context.Context, token, id string, page int) (objectaryPage, error) {
	var result objectaryPage
	if !validObjectaryID(id) || page < 1 || page > 10000 {
		return result, errToolArguments
	}
	q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(objectaryPageSize)}}
	resp, err := c.request(ctx, token, http.MethodGet, "/nodes/"+url.PathEscape(id)+"/children?"+q.Encode(), nil, "", "", 0)
	if err != nil {
		return result, err
	}
	if err := readObjectaryJSON(resp, &result); err != nil || result.Items == nil || len(result.Items) > objectaryPageSize ||
		result.Page != page || result.Size < 1 || result.Size > objectaryPageSize || result.Total < 0 {
		return result, errObjectaryUnavailable
	}
	return result, nil
}

func (c *objectaryClient) eachChild(ctx context.Context, token, id string, visit func(objectaryNode) (bool, error)) error {
	for page := 1; page <= 100; page++ {
		result, err := c.children(ctx, token, id, page)
		if err != nil {
			return err
		}
		for _, node := range result.Items {
			if !node.Trashed {
				stop, err := visit(node)
				if stop || err != nil {
					return err
				}
			}
		}
		if page*result.Size >= result.Total {
			return nil
		}
		if len(result.Items) == 0 {
			return errObjectaryUnavailable
		}
	}
	return errObjectaryLimit
}

func (c *objectaryClient) upload(ctx context.Context, token, endpoint, name, version string, content []byte, out any) error {
	var frame bytes.Buffer
	writer := multipart.NewWriter(&frame)
	if _, err := writer.CreateFormFile("file", name); err != nil {
		return errObjectaryUnavailable
	}
	header := frame.Len()
	if err := writer.Close(); err != nil {
		return errObjectaryUnavailable
	}
	body := io.MultiReader(bytes.NewReader(frame.Bytes()[:header]), bytes.NewReader(content), bytes.NewReader(frame.Bytes()[header:]))
	resp, err := c.request(ctx, token, http.MethodPost, endpoint, body, writer.FormDataContentType(), version, int64(frame.Len()+len(content)))
	if err != nil {
		return err
	}
	return readObjectaryJSON(resp, out)
}
