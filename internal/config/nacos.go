package config

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/oekit/registry/nacos"
	"gopkg.in/yaml.v3"
)

// Only sync settings can come from the configuration center. In particular,
// a remote edit cannot redirect credentials, replace OIDC or relax authorization.
type remoteSync struct {
	Interval time.Duration `yaml:"sync_interval"`
	Projects string        `yaml:"manage_projects"`
}

func loadSyncConfig(c *Config, fetch func(nacos.Bootstrap) ([]byte, error)) error {
	flag := strings.TrimSpace(os.Getenv("NACOS_CONFIG_ENABLED"))
	if flag == "" || c.Demo {
		return nil
	}
	enabled, err := strconv.ParseBool(flag)
	if err != nil {
		return errors.New("invalid NACOS_CONFIG_ENABLED")
	}
	if !enabled {
		return nil
	}
	value := func(name string) string { return strings.TrimSpace(os.Getenv("NACOS_CONFIG_" + name)) }
	bs := nacos.Bootstrap{Addr: value("ADDR"), NamespaceId: value("NAMESPACE"), Group: value("GROUP"), DataId: value("DATA_ID"), Username: value("USERNAME"), Password: os.Getenv("NACOS_CONFIG_PASSWORD")}
	host, port, e := net.SplitHostPort(bs.Addr)
	n, pe := strconv.ParseUint(port, 10, 16)
	if e != nil || host == "" || strings.ContainsAny(host, "/\\@?# \t\r\n") || pe != nil || n == 0 || bs.DataId == "" || bs.NamespaceId == "" || (bs.Username == "") != (bs.Password == "") {
		return errors.New("invalid Nacos address, namespace, data ID or credentials")
	}
	if strings.EqualFold(os.Getenv("ARK_ENV"), "prod") && !strings.HasSuffix(bs.DataId, "-prod.yaml") {
		return errors.New("prod requires a -prod.yaml Nacos data ID")
	}
	if v := value("GRPC_PORT"); v != "" {
		bs.GrpcPort, err = strconv.ParseUint(v, 10, 16)
		if err != nil || bs.GrpcPort == 0 {
			return errors.New("invalid NACOS_CONFIG_GRPC_PORT")
		}
	} else if n > 64535 {
		return errors.New("set NACOS_CONFIG_GRPC_PORT for a high base port")
	}
	raw, err := fetch(bs)
	if err != nil {
		return errors.New("cannot load Nacos sync settings")
	}
	if len(raw) == 0 || len(raw) > 16384 {
		return errors.New("missing or oversized Nacos sync settings")
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var data remoteSync
	if dec.Decode(&data) != nil || dec.Decode(new(any)) != io.EOF || data.Interval < time.Second {
		return errors.New("invalid Nacos sync settings: expected sync_interval and optional manage_projects")
	}
	if data.Projects != "" && os.Getenv("ARK_MANAGE_PROJECTS") == "" {
		c.ManageProjects = data.Projects
	}
	c.Interval = data.Interval
	return nil
}

func fetchSyncConfig(bs nacos.Bootstrap) ([]byte, error) {
	client, err := nacos.NewConfigClient(bs)
	if err != nil {
		return nil, err
	}
	defer client.CloseClient()
	source := nacos.NewConfigSource(client, bs)
	for i := 0; i < 3; i++ {
		raw, e := source.Read()
		if e == nil && len(raw) > 0 {
			return raw, nil
		}
		if i < 2 {
			time.Sleep(time.Second << i)
		}
	}
	return nil, errors.New("Nacos first read failed")
}
