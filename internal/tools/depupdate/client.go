package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

var errNotFound = errors.New("not found")

// client fetches release metadata. Every endpoint is a field so that tests
// can point them at a local server.
type client struct {
	http      *http.Client
	githubAPI string
	goProxy   string
	goDev     string
	// downloadHosts are the hosts release assets may be downloaded from.
	downloadHosts []string
	token         string
	now           time.Time
	cache         map[string][]byte
}

func newClient() *client {
	return &client{
		http:          &http.Client{Timeout: 5 * time.Minute},
		githubAPI:     "https://api.github.com",
		goProxy:       "https://proxy.golang.org",
		goDev:         "https://go.dev",
		downloadHosts: []string{"github.com"},
		token:         os.Getenv("GH_TOKEN"),
		now:           time.Now().UTC(),
		cache:         map[string][]byte{},
	}
}

func (c *client) allowed(u string) bool {
	for _, base := range []string{c.githubAPI, c.goProxy, c.goDev} {
		if strings.HasPrefix(u, base+"/") {
			return true
		}
	}
	return false
}

// get fetches u and returns errNotFound for 404.
func (c *client) get(u, accept string) ([]byte, error) {
	if !c.allowed(u) {
		return nil, fmt.Errorf("unapproved metadata URL: %s", u)
	}
	key := accept + " " + u
	if body, ok := c.cache[key]; ok {
		return body, nil
	}
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "depupdate")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if strings.HasPrefix(u, c.githubAPI+"/") {
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %s", errNotFound, u)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: HTTP %d", u, resp.StatusCode)
	}
	c.cache[key] = body
	return body, nil
}

func (c *client) github(path string, v any) error {
	body, err := c.get(c.githubAPI+"/"+path, "application/vnd.github+json")
	if err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}

// githubRaw fetches a file of a repository at ref.
func (c *client) githubRaw(repo, file, ref string) ([]byte, error) {
	return c.get(fmt.Sprintf("%s/repos/%s/contents/%s?ref=%s", c.githubAPI, repo, file, url.QueryEscape(ref)), "application/vnd.github.raw+json")
}

// githubAPIRequest sends a write request to the GitHub API.
func (c *client) githubAPIRequest(method, path string, in, out any) error {
	if c.token == "" {
		return errors.New("GH_TOKEN is required")
	}
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.githubAPI+"/"+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "depupdate")
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("GitHub %s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// downloadSHA256 downloads a release asset and returns its SHA-256 digest.
func (c *client) downloadSHA256(u string) (string, error) {
	parsed, err := url.Parse(u)
	if err != nil {
		return "", err
	}
	ok := false
	for _, host := range c.downloadHosts {
		if parsed.Host == host {
			ok = true
		}
	}
	if !ok || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", fmt.Errorf("unapproved download URL: %s", u)
	}
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "depupdate")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: HTTP %d", u, resp.StatusCode)
	}
	h := sha256.New()
	if _, err := io.Copy(h, resp.Body); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
