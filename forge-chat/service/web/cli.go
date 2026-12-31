package web

import (
	"encoding/json"
	"errors"
	"strings"
)

const cliPath = "/v1/cli"

func isCLIPath(p string) bool {
	return p == cliPath || strings.HasPrefix(p, cliPath+"/")
}

type clientCLI struct {
	Client         string `json:"client"`
	Version        string `json:"version"`
	BundledVersion string `json:"bundledVersion,omitempty"`
	Managed        bool   `json:"managed"`
	Updating       bool   `json:"updating"`
	CanUpdate      bool   `json:"canUpdate"`
	Error          string `json:"error,omitempty"`
}

func (c clientCLI) valid() bool {
	if !supportedClient(c.Client) || len(c.Version) > 64 || len(c.BundledVersion) > 64 || len(c.Error) > 240 {
		return false
	}
	return !hasControlChar(c.Version) && !hasControlChar(c.BundledVersion) && !hasControlChar(c.Error)
}

type clientCLIListing struct {
	Clients []clientCLI `json:"clients"`
}

func decodeCLIListing(data []byte) (clientCLIListing, error) {
	var listing clientCLIListing
	if err := json.Unmarshal(data, &listing); err != nil {
		return clientCLIListing{}, errors.New("invalid CLI listing")
	}
	if listing.Clients == nil {
		listing.Clients = []clientCLI{}
	}
	for _, item := range listing.Clients {
		if !item.valid() {
			return clientCLIListing{}, errors.New("invalid CLI status")
		}
	}
	return listing, nil
}

func decodeCLIItem(data []byte) (clientCLI, error) {
	var item clientCLI
	if err := json.Unmarshal(data, &item); err != nil || !item.valid() {
		return clientCLI{}, errors.New("invalid CLI update status")
	}
	return item, nil
}
