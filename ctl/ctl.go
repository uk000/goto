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

package ctl

import (
	"flag"
	"goto/pkg/global"
	"goto/pkg/util"
	"log"
	"os"

	"sigs.k8s.io/yaml"
)

type GotoConfig struct {
	Filepath  string      `yaml:"-"`
	Name      string      `yaml:"name"`
	Order     int         `yaml:"order"`
	TLS       *TLSConfigs `yaml:"tls"`
	Listeners Listeners   `yaml:"listeners"`
	Scripts   *Scripts    `yaml:"scripts,omitempty"`
	GRPC      *GRPC       `yaml:"grpc,omitempty"`
	Registry  *Registry   `yaml:"registry,omitempty"`
	Traffic   *Traffic    `yaml:"traffic,omitempty"`
	Jobs      *Jobs       `yaml:"jobs,omitempty"`
	MCP       *MCP        `yaml:"mcp,omitempty"`
	A2A       *A2A        `yaml:"a2a,omitempty"`
	HTTP      *HTTP       `yaml:"http,omitempty"`
	Proxies   []*Proxy    `yaml:"proxy,omitempty" json:"proxy,omitempty"`
}

var (
	ApplyFlagSet = flag.NewFlagSet("apply", flag.ExitOnError)
)

func Ctl(args []string) {
	if len(args) == 0 {
		log.Println("No command given. Commands are [ctx] and [apply].")
		return
	}
	loadOrCreateContextFile()
	switch args[0] {
	case "ctx":
		ctlCtx(args[1:])
	case "apply":
		ctlApply(args[1:])
	}
}

func ctlApply(args []string) {
	ApplyFlagSet.Parse(args)
	loadContext()
	if currentContext == nil {
		// Without the default context either, there is no goto to send the config to.
		log.Printf("Context [%s] not found, and there is no default context. Nothing was applied.\n", global.CtlConfig.Context)
		return
	}
	config := ReadConfigFromFile(global.CtlConfig.ConfigFile)
	if config != nil {
		processTLS(config.TLS)
		processListeners(config.Listeners)
		processScripts(config.Scripts)
		processMCP(config)
		processA2A(config)
		processProxy(config)
		processHTTP(config)
	}
}

func ReadConfigFromFile(filePath string) *GotoConfig {
	if data, err := os.ReadFile(filePath); err == nil {
		return ParseConfig(filePath, data)
	} else {
		log.Printf("Failed to read config path [%s] with error: %s\n", filePath, err.Error())
	}
	return nil
}

func ParseConfig(filePath string, yamlData []byte) *GotoConfig {
	config := &GotoConfig{}
	jsonData, err := yaml.YAMLToJSON(yamlData)
	if err != nil {
		log.Printf("Failed to unmarshal yaml config with error: %s\n", err.Error())
		return nil
	}
	if err := util.ReadJsonFromBytes(jsonData, config); err != nil {
		log.Printf("Failed to unmarshal json config with error: %s\n", err.Error())
		return nil
	}
	config.Filepath = filePath
	return config
}
