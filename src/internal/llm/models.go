package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"novera/internal/netsafe"
	"novera/internal/providerhttp"
	"novera/internal/settings"
)

// ListModels asks the configured provider for its available models (powers the
// model picker; also a connectivity check).
func (s *Service) ListModels() ([]string, error) {
	lease, err := s.beginRequest(requestKindModelList)
	if err != nil {
		return nil, err
	}
	defer s.finishRequest(lease)

	appSettings, err := settings.LoadForProvider(s.settings)
	if err != nil {
		return nil, err
	}
	cfg := appSettings.LLM
	if err := requestSetupError(lease); err != nil {
		return nil, err
	}
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		return nil, errors.New("Set a base URL first.")
	}
	if err := netsafe.ValidateEndpoint(base); err != nil {
		return nil, err
	}
	key, err := s.resolveKey(cfg)
	if err != nil {
		return nil, err
	}
	if err := requestSetupError(lease); err != nil {
		return nil, err
	}
	if err := netsafe.ValidateCredentialTransport(base, key); err != nil {
		return nil, err
	}
	if err := requestSetupError(lease); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(lease.ctx, 12*time.Second)
	defer cancel()
	models, err := s.listModels(ctx, base, key)
	if lease.ctx.Err() != nil {
		return nil, ErrServiceShuttingDown
	}
	return models, err
}

func (s *Service) listModels(ctx context.Context, base, key string) ([]string, error) {
	endpoint := strings.TrimRight(base, "/") + "/models"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := s.http.Do(httpReq)
	if err != nil {
		return nil, errors.New(friendlyErr(err, base))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("provider returned HTTP %d: %s", resp.StatusCode, providerhttp.ReadErrorDetail(resp, key))
	}
	rawPayload, err := providerhttp.ReadAll(resp, providerhttp.MaxModelListResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("could not read the provider's model list: %w", err)
	}
	return decodeModelList(rawPayload)
}

// decodeModelList walks the provider object token-by-token so the entry-count
// limit is enforced before a large JSON array can amplify into a large Go
// slice. It also rejects duplicate data fields instead of allowing a later one
// to conceal an oversized first value.
func decodeModelList(rawPayload []byte) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(rawPayload))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errors.New("could not parse the provider's model list")
	}

	models := []string{}
	seenIDs := map[string]struct{}{}
	seenData := false
	var providerErr *providerError

	for dec.More() {
		keyToken, err := dec.Token()
		if err != nil {
			return nil, errors.New("could not parse the provider's model list")
		}
		key, ok := keyToken.(string)
		if !ok {
			return nil, errors.New("could not parse the provider's model list")
		}

		switch key {
		case "data":
			if seenData {
				return nil, errors.New("provider model list contains duplicate data fields")
			}
			seenData = true
			arrayStart, err := dec.Token()
			if err != nil || arrayStart != json.Delim('[') {
				return nil, errors.New("provider model list data must be an array")
			}
			count := 0
			for dec.More() {
				count++
				if count > maxModelCount {
					return nil, fmt.Errorf("provider returned too many models (maximum %d)", maxModelCount)
				}
				var model *struct {
					ID string `json:"id"`
				}
				if err := dec.Decode(&model); err != nil {
					return nil, errors.New("could not parse the provider's model list")
				}
				if model == nil {
					continue
				}
				if len(model.ID) > maxModelIDBytes {
					return nil, fmt.Errorf("provider returned a model id longer than %d bytes", maxModelIDBytes)
				}
				id := strings.TrimSpace(model.ID)
				if id == "" {
					continue
				}
				if _, exists := seenIDs[id]; !exists {
					seenIDs[id] = struct{}{}
					models = append(models, id)
				}
			}
			if end, err := dec.Token(); err != nil || end != json.Delim(']') {
				return nil, errors.New("could not parse the provider's model list")
			}
		case "error":
			if err := dec.Decode(&providerErr); err != nil {
				return nil, errors.New("could not parse the provider's model list")
			}
		default:
			var discard json.RawMessage
			if err := dec.Decode(&discard); err != nil {
				return nil, errors.New("could not parse the provider's model list")
			}
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nil, errors.New("could not parse the provider's model list")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("could not parse the provider's model list")
	}
	if providerErr != nil {
		message := truncateProtocolMessage(strings.TrimSpace(providerErr.Message), maxProviderErrorMessageBytes)
		if message == "" {
			message = "unspecified provider error"
		}
		return nil, fmt.Errorf("provider model-list error: %s", message)
	}
	if !seenData {
		return nil, errors.New("provider model list is missing the required data array")
	}
	sort.Strings(models)
	return models, nil
}
