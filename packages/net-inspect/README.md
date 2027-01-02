# 网络卫士 (NetInspect)

`NetInspect` 是一个用 Go 编写的本机命令行工具，用于网络诊断和 Clash / Mihomo 节点延迟测试。它没有服务端，也没有 Web UI。

完整的链路、MTU、套接字、代理和修复流程支持 Windows 与 macOS。Linux 及其他系统可以编译和运行，但这些平台相关检查会明确报告“未实现”，不会把缺失实现说成 MTU 探测失败。Hosts 审计和 DNS 查询在这些系统上仍会执行。

---

## 核心特性

1. **网络诊断**（Windows 与 macOS）：
   * 读取默认网关并测试延迟与丢包。找不到网关时不会改用写死的 `192.168.1.1`。
   * 用带不分片标志的 ICMP 探测路径 MTU。目标不应答时结果为“无法判定”，平台未实现时直接说明未实现。
   * 统计本机非监听 TCP 套接字和 UDP 套接字，并检查 CLOSE_WAIT 堆积。这个数量不是路由器 NAT 表容量。
   * 检查系统代理、PAC、环境变量代理，以及带有可路由地址的隧道接口。仅启用 PAC 时，不会因为没有手动代理地址就判定代理失效。
   * 审计 Hosts：本机回环或 `0.0.0.0` 屏蔽会作为本地覆盖提示；关注域名被指到内网地址，或公网地址与公共 DNS 结果不一致时，才记为异常。
   * DNS 会查询本地解析、AliDNS 和 DNSPod。只有公共解析成功返回后，才会比较本地答案与公共答案是否有交集。公共解析失败时，不会宣称地址安全。CDN 可能导致答案不同，这种情况记为不一致，而不是直接判定劫持。
2. **Clash 节点延迟测试**（`-clash`）：
   * 自动查找 Clash Verge、Clash Verge Rev、Mihomo Party、Clash Nyanpasu 以及常见 Mihomo 配置，优先读取 `clash-verge.yaml` 这类运行配置，并包含 Linux 上的 `~/.local/share` 与 `~/.config` 目录。
   * 只测试类型白名单中的叶子节点，并排除 `DIRECT`、`REJECT`、`GLOBAL`。
   * 并发数必须大于 0，超时必须大于 0，目标列表不能为空。未完成的测试显示为 `No result`，不会显示成 `0 ms`。
   * 手动指定 `-clash-api` 但未提供 `-clash-secret` 时，仍会读取已发现配置或环境变量 `CLASH_SECRET` 中的密钥。
3. **交互式修复**：
   * 只删除已标记的 Hosts 映射，不把整个 Hosts 文件替换成默认模板。
   * 第一次修复会写入 `hosts.bak`；之后的修复不会覆盖这份备份，并另外保存带时间戳的备份。
   * Windows 重新获取地址时只作用于当前选中的网卡。
   * 标准输入不是终端时，工具会自动选择默认网卡，并跳过修复确认。

诊断或 Clash 测试失败时，进程以非 0 状态退出。`-json` 会输出机器可读结果。`-version` 打印版本。

---

## 编译

需要 Go 1.24 或更高版本。在本目录执行：

```bash
go build -o net_inspect
```

交叉编译示例：

```bash
GOOS=windows GOARCH=amd64 go build -o net_inspect.exe
GOOS=darwin GOARCH=amd64 go build -o net_inspect_darwin_amd64
GOOS=darwin GOARCH=arm64 go build -o net_inspect_darwin_arm64
```

---

## 使用

直接运行进入网络诊断。传入 `-clash` 则进入节点延迟测试。

### 网络诊断

```bash
# Windows
.\net_inspect.exe

# macOS。修改 Hosts 或更新 DHCP 时需要管理员权限
sudo ./net_inspect
```

诊断结束后，如果存在可自动处理的问题，程序会询问是否修复。输入 `yes` 确认，或 `no` 跳过。MTU、双重 NAT、CLOSE_WAIT 等没有自动修复的项目会提示需要人工查看。

### Clash 节点延迟测试

Clash Verge Rev 默认可能不开放 TCP 外部控制器。需要先在客户端中启用外部控制器。控制器端口默认是 `9097`，`7897` 是混合代理端口，不是 API 端口。

```bash
net_inspect -clash
```

```bash
net_inspect -clash -clash-hosts https://github.com,https://www.youtube.com,http://www.gstatic.com/generate_204
```

```bash
net_inspect -clash -clash-api 127.0.0.1:9097 -clash-secret "your_secret_token_here"
```

如果只指定 API、不指定密钥，工具仍会尝试读取本机配置中的 secret。

```bash
net_inspect -clash -clash-concurrency 25 -clash-timeout 2000
```

非本机控制器如果使用 HTTP，密钥会以明文发送。这种情况会给出警告。

---

## 命令行参数

| 参数 | 默认值 | 作用 |
| :--- | :--- | :--- |
| `-clash` | `false` | 开启 Clash 节点延迟测试 |
| `-clash-hosts` | `http://www.google.com/generate_204,https://www.github.com` | 逗号分隔的测试目标 URL |
| `-clash-api` | `""` | 手动指定控制器地址，例如 `127.0.0.1:9097`。留空则自动探测 |
| `-clash-secret` | `""` | 手动指定控制器密钥。留空则读取配置或 `CLASH_SECRET` |
| `-clash-concurrency` | `15` | 并发测试数，必须大于 0 |
| `-clash-timeout` | `3000` | 单个测试超时，单位毫秒，必须大于 0 |
| `-json` | `false` | 输出 JSON，并跳过交互确认 |
| `-version` | `false` | 打印版本后退出 |

---

## 目录结构

* `main.go`: 入口、参数、语言资源和退出码。
* `clash.go`: 配置查找、参数校验、并发测速和结果展示。
* `diagnose.go`: 通用诊断、Hosts 判定、DNS 比较和 MTU 搜索。
* `hosts.go`: Hosts 备份，以及只删除已标记映射。
* `diagnose_windows.go` / `fix_windows.go`: Windows 诊断与修复。
* `diagnose_darwin.go` / `fix_darwin.go`: macOS 诊断与修复。
* `diagnose_others.go` / `fix_others.go`: 其他系统上的未实现提示，以及可用的 Hosts 修复。
* `diagnose_test.go` / `clash_test.go`: ping 解析、Hosts 判定、备份和 Clash 参数/配置探测测试。
