/**
 * Copyright 2026 uk
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package registryclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"goto/pkg/constants"
	"goto/pkg/global"
	"goto/pkg/transport"
	"goto/pkg/util"
	"goto/pkg/util/payload"
	"io"
	"strings"
)

type RegistryClient struct {
	client      transport.ClientTransport
	baseURL     string
	basePeerURL string
}

type RegistryLockerClient struct {
	*RegistryClient
	context string
	locker  string
}

var (
	DefaultClient *RegistryClient
)

// InitRegistryClient creates the DefaultClient registry client.
func InitRegistryClient() {
	DefaultClient = NewRegistryClient()
}

// NewRegistryClient creates a client for the registry URL configured in global.Self and this peer's URL under it.
func NewRegistryClient() *RegistryClient {
	baseURL := fmt.Sprintf("%s/registry", global.Self.RegistryURL)
	basePeerURL := fmt.Sprintf("%s/peers/%s/%s", baseURL, global.Self.Name, global.Self.Address)
	return &RegistryClient{
		client:      transport.CreateDefaultHTTPClient(global.Self.ServerPort, "RegistryClient", false, false, false, "", nil),
		baseURL:     baseURL,
		basePeerURL: basePeerURL,
	}
}

// OpenLocker opens the locker, within the context if given, on the registry and returns a client scoped to it.
func (rc *RegistryClient) OpenLocker(context, locker string) (*RegistryLockerClient, error) {
	if err := rc.checkRegistry(); err != nil {
		return nil, err
	}
	url := ""
	if context != "" {
		url = fmt.Sprintf("%s/context/%s/lockers/%s/open", rc.baseURL, context, locker)
	} else {
		url = fmt.Sprintf("%s/lockers/%s/open", rc.baseURL, locker)
	}
	err := rc.post(url)
	if err != nil {
		return nil, err
	}
	return &RegistryLockerClient{RegistryClient: rc, context: context, locker: locker}, nil
}

// Store stores the data at the keys in the locker.
func (rc *RegistryLockerClient) Store(keys []string, data any) error {
	return rc.putDataInLocker(false, keys, data)
}

// StorePeer stores the data at the keys in this peer's locker.
func (rc *RegistryLockerClient) StorePeer(keys []string, data any) error {
	return rc.putDataInLocker(true, keys, data)
}

// GetJSON reads the data at the keys in the locker as a JSON map.
func (rc *RegistryLockerClient) GetJSON(keys []string) (map[string]any, error) {
	return rc.getJSONFromLocker(false, keys)
}

// LoadJSON reads the data at the keys in the locker and unmarshals it into j.
func (rc *RegistryLockerClient) LoadJSON(keys []string, j any) error {
	b, err := rc.getDataFromLocker(false, keys)
	if err != nil {
		return err
	}
	err = json.Unmarshal(b, j)
	return err
}

// GetData reads the raw data at the keys in the locker.
func (rc *RegistryLockerClient) GetData(keys []string) ([]byte, error) {
	return rc.getDataFromLocker(false, keys)
}

// GetPeerJSON reads the data at the keys in this peer's locker as a JSON map.
func (rc *RegistryLockerClient) GetPeerJSON(keys []string) (map[string]any, error) {
	return rc.getJSONFromLocker(true, keys)
}

// GetPeerData reads the raw data at the keys in this peer's locker.
func (rc *RegistryLockerClient) GetPeerData(keys []string) ([]byte, error) {
	return rc.getDataFromLocker(true, keys)
}

// getJSONFromLocker reads the data at the keys from the locker or this peer's locker, and parses it as a JSON map.
func (rc *RegistryLockerClient) getJSONFromLocker(peer bool, keys []string) (map[string]any, error) {
	b, err := rc.getDataFromLocker(peer, keys)
	if err != nil {
		return nil, err
	}
	j := map[string]any{}
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, err
	}
	return j, nil
}

// getDataFromLocker fetches the data at the keys from the locker or this peer's locker, if the registry is configured.
func (rc *RegistryLockerClient) getDataFromLocker(peer bool, keys []string) ([]byte, error) {
	if err := rc.checkRegistry(); err != nil {
		return nil, err
	}
	url := ""
	path := strings.Join(keys, ",")
	if peer {
		url = fmt.Sprintf("%s/locker/get/%s", rc.basePeerURL, path)
	} else if rc.context != "" {
		url = fmt.Sprintf("%s/context/%s/lockers/%s/get/%s", rc.baseURL, rc.context, rc.locker, path)
	} else {
		url = fmt.Sprintf("%s/lockers/%s/get/%s", rc.baseURL, rc.locker, path)
	}
	return rc.get(url)
}

// putDataInLocker posts the data to the keys in the locker or this peer's locker, if the registry is configured.
func (rc *RegistryLockerClient) putDataInLocker(peer bool, keys []string, data any) error {
	if err := rc.checkRegistry(); err != nil {
		return err
	}
	url := ""
	path := strings.Join(keys, ",")
	if peer {
		url = fmt.Sprintf("%s/locker/store/%s", rc.basePeerURL, path)
	} else if rc.context != "" {
		url = fmt.Sprintf("%s/context/%s/lockers/%s/store/%s", rc.baseURL, rc.context, rc.locker, path)
	} else {
		url = fmt.Sprintf("%s/lockers/%s/store/%s", rc.baseURL, rc.locker, path)
	}
	return rc.postWithInput(url, data)
}

// checkRegistry returns an error if the registry URL is not set or locker use is disabled.
func (rc *RegistryClient) checkRegistry() error {
	if !global.Flags.UseLocker || global.Self.RegistryURL == "" {
		return errors.New("Registry not configured or locker use disabled")
	}
	return nil
}

// postWithInputAndOutput posts the input as JSON and passes the response body to the callback, failing on a status of 400 or above.
func (rc *RegistryClient) postWithInputAndOutput(url string, input any, callback func([]byte)) (err error) {
	var body io.Reader
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	} else {
		body = util.EmptyBody()
	}
	resp, err := rc.client.HTTP().Post(url, constants.ContentTypeJSON, body)
	if resp != nil {
		defer payload.CloseResponse(resp)
	}
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("Failed to post data to registry with status code: %d, status: %s. URL: %s", resp.StatusCode, resp.Status, url)
	}
	if callback != nil {
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		callback(b)
	}
	return nil
}

// postWithInput posts the input as JSON and ignores the response body.
func (rc *RegistryClient) postWithInput(url string, input any) (err error) {
	return rc.postWithInputAndOutput(url, input, nil)
}

// post posts with an empty body and ignores the response body.
func (rc *RegistryClient) post(url string) (err error) {
	return rc.postWithInputAndOutput(url, nil, nil)
}

// get gets the URL and returns the response body, failing on a status of 400 or above.
func (rc *RegistryClient) get(url string) (data []byte, err error) {
	resp, err := rc.client.HTTP().Get(url)
	if err != nil {
		return nil, err
	}
	// the body is to be read and closed whatever the status is, or the connection can't be used again
	defer payload.CloseResponse(resp)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("Failed to get data from registry with status code: %d, status: %s. URL: %s", resp.StatusCode, resp.Status, url)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	return b, nil
}
