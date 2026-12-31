package main

// 本文件用表驱动 t.Run 核对组合根的 production 强校验与失败关闭。
// 覆盖逐项缺配置、模块独立监听、两库角色围栏与真实适配器注入四类边界。
// 断言同时核对已登记错误码与可安全展示描述，不以裸错误或部分装配放行。
// 测试不读取证书文件、不启动监听，避免依赖外部夹具。

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	tasks "github.com/dashu-ai-lab/dashu-task/internal/task-coordinator"
)

// cleanEnv 清空所有组合根配置键，保证用例之间不受外部环境干扰。
func cleanEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		envMode, envEnvironment, envAddress, envFacet, envTLSCert, envTLSKey,
		envCAFile, envClientCertPin, envAudience, envRuntimeDSN, envRuntimeRole,
		envMaterialDSN, envMaterialRole, envSecretRef, envMeteringOrigin,
		envExecutionOrigin, envIdentityOrigin, envArtifactOrigin, envModuleListen,
		envPreviewTTLSecs, envLeaseTTLSecs,
	} {
		t.Setenv(key, "")
	}
}

// validConfig 给出一份完整的 production 配置，供逐项缺配置反例修改。
func validConfig() Config {
	return Config{
		Mode: ModeProduction, Environment: "production-env", Address: "10.0.0.10:8443",
		Facet: FacetBFF, TLSCertFile: "/etc/task/tls.crt", TLSKeyFile: "/etc/task/tls.key",
		CAFile: "/etc/task/ca.pem", ClientCertFile: "/etc/task/control-peer.pem",
		Audience: hostAudience, SecretRef: "vault://task/secret",
		RuntimeDSN: "postgres://runtime", RuntimeRole: "task_runtime_app",
		MaterialDSN: "postgres://material", MaterialRole: "task_material_reader",
		MeteringOrigin: "https://metering.internal", ExecutionOrigin: "https://execution.internal",
		IdentityOrigin: "https://identity.internal", ArtifactOrigin: "https://artifact.internal",
		PreviewTTL: 30 * time.Second, LeaseTTL: 90 * time.Second,
	}
}

// assertCodedReject 校验错误为已登记带码错误，且同时含码与描述。
func assertCodedReject(t *testing.T, err error, want tasks.Fault) {
	t.Helper()
	if err == nil {
		t.Fatal("缺项必须拒绝启动，不得降级或回落试点")
	}
	var fault tasks.Fault
	if !errors.As(err, &fault) {
		t.Fatalf("拒绝错误须为具名带码错误：%v", err)
	}
	if fault.Code() != want {
		t.Fatalf("错误码应为 %d，实际 %d", want, fault.Code())
	}
	message := fault.Code().Describe()
	if message == "" {
		t.Fatal("拒绝错误须带可安全展示的错误描述")
	}
	text := err.Error()
	if !strings.Contains(text, strconv.Itoa(int(want))) || !strings.Contains(text, message) {
		t.Fatalf("错误文本须同时含码与描述：%s", text)
	}
}

// TestValidateRejectsMissingConfig 逐项核对缺任一配置都带码带描述拒绝启动。
func TestValidateRejectsMissingConfig(t *testing.T) {
	cleanEnv(t)
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"模式非 production", func(c *Config) { c.Mode = "pilot" }},
		{"缺环境", func(c *Config) { c.Environment = "" }},
		{"缺分面", func(c *Config) { c.Facet = "" }},
		{"缺监听地址", func(c *Config) { c.Address = "" }},
		{"环回监听", func(c *Config) { c.Address = "127.0.0.1:8443" }},
		{"缺 TLS 证书", func(c *Config) { c.TLSCertFile = "" }},
		{"缺 TLS 私钥", func(c *Config) { c.TLSKeyFile = "" }},
		{"缺 CA", func(c *Config) { c.CAFile = "" }},
		{"缺客户端证书固定值", func(c *Config) { c.ClientCertFile = "" }},
		{"受众不符", func(c *Config) { c.Audience = "runtimeRead" }},
		{"缺秘密引用", func(c *Config) { c.SecretRef = "" }},
		{"缺运行库 DSN", func(c *Config) { c.RuntimeDSN = "" }},
		{"缺运行库角色", func(c *Config) { c.RuntimeRole = "" }},
		{"缺材料库 DSN", func(c *Config) { c.MaterialDSN = "" }},
		{"缺材料库角色", func(c *Config) { c.MaterialRole = "" }},
		{"两库共用 DSN", func(c *Config) { c.MaterialDSN = c.RuntimeDSN }},
		{"两库共用写角色", func(c *Config) { c.MaterialRole = c.RuntimeRole }},
		{"缺计量权威地址", func(c *Config) { c.MeteringOrigin = "" }},
		{"缺执行权威地址", func(c *Config) { c.ExecutionOrigin = "" }},
		{"缺身份权威地址", func(c *Config) { c.IdentityOrigin = "" }},
		{"缺成果权威地址", func(c *Config) { c.ArtifactOrigin = "" }},
		{"权威地址非 HTTPS", func(c *Config) { c.IdentityOrigin = "http://identity.internal" }},
		{"缺预览有效期", func(c *Config) { c.PreviewTTL = 0 }},
		{"缺租约有效期", func(c *Config) { c.LeaseTTL = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.mutate(&cfg)
			assertCodedReject(t, Validate(cfg), tasks.Invalid)
			// 组合根不得绕过 Validate 形成部分装配。
			server, closeFn, err := assemble(cfg, External{})
			assertCodedReject(t, err, tasks.Invalid)
			if server != nil || closeFn != nil {
				t.Fatal("缺配置不得返回可用服务或关闭函数")
			}
		})
	}
}

// TestValidateRejectsIndependentModuleListener 核对单一宿主监听不被拆成模块地址。
func TestValidateRejectsIndependentModuleListener(t *testing.T) {
	cleanEnv(t)
	t.Run("模块独立地址", func(t *testing.T) {
		t.Setenv(envModuleListen, "127.0.0.1:9090")
		assertCodedReject(t, Validate(validConfig()), tasks.Invalid)
	})
}

// TestValidateAcceptsCompleteProduction 核对完整配置通过且 Load 不采信默认值。
func TestValidateAcceptsCompleteProduction(t *testing.T) {
	cleanEnv(t)
	t.Run("完整配置", func(t *testing.T) {
		if err := Validate(validConfig()); err != nil {
			t.Fatalf("完整 production 配置应通过强校验：%v", err)
		}
	})
	t.Run("Load 不合成默认角色或缺项", func(t *testing.T) {
		cfg := Load()
		if cfg.Mode != "" || cfg.RuntimeRole != "" || cfg.MaterialRole != "" ||
			cfg.Audience != "" || cfg.PreviewTTL != 0 {
			t.Fatal("Load 不得为缺失环境合成默认模式、角色、受众或有效期")
		}
		assertCodedReject(t, Validate(cfg), tasks.Invalid)
	})
}

// TestAssembleRequiresRealAdapters 核对权威端口未装配时失败关闭。
func TestAssembleRequiresRealAdapters(t *testing.T) {
	cleanEnv(t)
	t.Run("空 External", func(t *testing.T) {
		server, closeFn, err := assemble(validConfig(), External{})
		assertCodedReject(t, err, tasks.PolicyDown)
		if server != nil || closeFn != nil {
			t.Fatal("权威不可用不得返回可用服务")
		}
	})
}
