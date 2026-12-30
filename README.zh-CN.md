# <img src="frontend/public/assets/favicon.svg" width="44" height="44" align="texttop" alt=""> 2S-UI
[English](README.md) · [فارسی](README.fa.md) · [Tiếng Việt](README.vi.md) · [简体中文](README.zh-CN.md) · [繁體中文](README.zh-TW.md) · [Русский](README.ru.md)

2S-UI 是一个开源的 [Sing-Box](https://github.com/SagerNet/sing-box) 管理面板，它提供简洁、多语言的界面，用于部署、配置和监控各种代理与 VPN 协议——从单台 VPS 到多节点部署。

2S-UI 由 s-ui 分支而来，重写了整套前端，新增了许多提升使用体验的功能。

![](https://img.shields.io/github/v/release/shenaba/2s-ui.svg)
[![Docker Pulls](https://img.shields.io/docker/pulls/shenaba/2s-ui.svg)](https://hub.docker.com/r/shenaba/2s-ui)
[![Go Report Card](https://goreportcard.com/badge/github.com/shenaba/2s-ui)](https://goreportcard.com/report/github.com/shenaba/2s-ui)
[![Downloads](https://img.shields.io/github/downloads/shenaba/2s-ui/total.svg)](https://github.com/shenaba/2s-ui/releases)
[![License](https://img.shields.io/badge/license-GPL%20V3-blue.svg?longCache=true)](https://www.gnu.org/licenses/gpl-3.0.en.html)

> **免责声明：** 本项目仅供个人学习与交流使用，请勿用于非法用途，请勿用于生产环境。

<a href="https://nowpayments.io/donation/shenaba" target="_blank" rel="noreferrer noopener">
  <img src="https://nowpayments.io/images/embeds/donation-button-white.svg" alt="Crypto donation button by NOWPayments">
</a>

## 功能

- **多协议** —— VLESS、VMess、Trojan、Shadowsocks、Hysteria2、TUIC、AnyTLS 等入站与
  出站，以及 WireGuard、WARP、Tailscale 端点（[完整列表](#protocols)）。
- **TLS 集中管理** —— Reality、uTLS 指纹、XTLS，以及一次注册、按入站选用的证书。
- **路由规则** —— 按域名、IP、端口、协议、进程、用户和 rule-set 匹配，支持 and/or 组合，
  DNS 规则独立成套。
- **全新安装的路由默认值** —— 默认拒绝代理访问私网、回环、链路本地和运营商共享地址，
  代理里的 DNS 请求通过公共 DoH 解析。升级和还原已有配置不会改动原有规则。
- **客户端管理** —— 流量配额、到期日期、IP 限制、实时在线状态，以及一键分享链接、
  二维码和订阅。
- **流量统计** —— 按入站、按客户端、按出站统计，并支持重置控制。
- **订阅链接** —— `link`、`json`、`clash` 三种格式，回传用量与到期时间，并可并入外部链接。服务端默认只拉取公网 HTTP(S) 订阅，每个来源最多 2,000 项。内网源可用环境变量 `SUI_EXTERNAL_SUB_LAN_ORIGINS` 显式授权，填写协议、私网 IP 和端口（如 `https://192.168.1.8:8443`），多个来源以逗号分隔，内网源不能重定向。地址里有订阅令牌时请使用 HTTPS；URL 内的基本认证凭据仅支持 HTTPS。需要本地文件或特权网络选项的节点不会导入。
- **多节点集群** —— 节点状态监控、跨节点共享用户、多节点线路合并进同一条订阅
  （[详见下文](#多节点集群)）。
- **HTTPS 自动化** —— Let's Encrypt 自动签发与续期，以及自动生成的 nginx 反向代理
  （[详见下文](#域名与证书)）。
- **通知** —— 节点、核心、出站、客户端、资源与登录事件推送到 Telegram、webhook 或邮件，
  外加一个可以在手机上操作面板的 Telegram 机器人（[详见下文](#通知与-telegram-机器人)）。
- **登录防护** —— 落库的失败次数限速、TOTP 两步验证，以及改凭据后作废所有已签发的会话
  （[详见下文](#登录防护)）。
- **一键更新** —— 面板内原地升级，带校验和验证。
- **全新界面** —— 从零重写的前端、自研组件、深浅双主题、六种语言（含 RTL）。

<details id="protocols">
  <summary>支持的协议</summary>

- 通用协议：Mixed, SOCKS, HTTP/HTTPS, Direct, Tun, Redirect, TProxy
- V2Ray 系列：VLESS, VMess, Trojan, Shadowsocks（支持 `plugin` / `plugin_opts`）
- 其他协议：ShadowTLS, Hysteria, Hysteria2, Naive¹, TUIC, AnyTLS, Snell²
- 仅入站：Cloudflared, Mieru³
- 仅出站：Tor, SSH, Bridge, Selector, URLTest
- Endpoints：WireGuard、WARP、Tailscale、OpenConnect、OpenVPN——可单个测延迟，也可一键测全部
- 支持 XTLS 协议，出站表单支持 Hysteria 端口跳跃

<sup>1</sup> Naive 依赖 cronet 工具链，并非所有平台都能编译：官方 Linux 发布版只在
amd64、arm64、armv7 和 386 上带这个协议。在 armv6、armv5、s390x 上使用 Naive 出站会提示
该二进制未编译此协议。

<sup>2</sup> sing-box 的 Snell 入站只支持 v5 和 v6，出站只支持 v4 和 v6，所以只有 v6 监听会生成
客户端配置；v5 监听面向手动配置的客户端（Surge）。

<sup>3</sup> Mieru 不是 sing-box 自带的协议，所以 sing-box JSON 订阅里不包含它（官方 sing-box
客户端不认）；客户端可通过 Clash 订阅或 `mierus://` 分享链接使用。

</details>

## 语言

English · Farsi · Vietnamese · Chinese (Simplified) · Chinese (Traditional) · Russian

## 支持平台

| 平台 | 架构 | 状态 |
| ---- | ---- | ---- |
| Linux | amd64, arm64, armv7, armv6, armv5, 386, s390x | 支持 |
| Windows | amd64, 386, arm64 | 支持 |
| macOS | amd64, arm64 | 实验性 |

## 截图

!["Main"](frontend/media/main.png)

[更多 UI 截图](frontend/screenshots.md)

## API 文档

[API Documentation Wiki](https://github.com/shenaba/2s-ui/wiki/API-Documentation)

## sing-box 订阅分组

「设置 → JSON 订阅」的模板里可以写顶层 `outbound_groups`，为 `?format=json` 订阅添加 sing-box 的 `selector` / `urltest` 分组，也可直接声明自定义标签的 `direct` / `block` 出站，`rules` 的 `outbound` 和 `final` 可以指向它们。分组成员写法与 Clash 模板的 `proxy-groups` 一致，由面板按每个订阅者展开。

<details>
  <summary>成员写法与示例</summary>

- `all`（不区分大小写）展开为该订阅者的全部节点。与 Clash 模板不同，这里不需要打开开关，`all` 总会展开；
- `filter` 是正则，匹配到的节点追加到成员之后。要选单个节点，写 `^节点名$`；
- 其余成员只能是 `outbound_groups` 中的其他条目或 `proxy`、`auto`、`direct`、`block`，写错会在保存时报错。节点标签因订阅者而异，不能直接写在成员里；
- `default` 指向某个节点而该订阅者没有时，会被省略；没有节点的订阅者也会跳过 `auto`；
- `type: "direct"` 和 `type: "block"` 可直接声明自定义标签的直连或阻断出站（无需用单成员 `selector` 包装），支持标准 sing-box 选项（如 `direct` 的 `domain_resolver`），可被其他分组、`rules[].outbound` 和 `final` 引用。

```json
{
  "outbound_groups": [
    { "type": "direct", "tag": "直连" },
    { "type": "block", "tag": "广告拦截" },
    { "type": "urltest", "tag": "自动选择", "outbounds": ["all"], "interval": "10m" },
    { "type": "selector", "tag": "日本", "filter": "日本|JP" },
    { "type": "selector", "tag": "视频", "outbounds": ["自动选择", "日本", "直连"], "default": "自动选择" }
  ],
  "rules": [
    { "action": "route", "domain_suffix": ["youtube.com"], "outbound": "视频" },
    { "action": "route", "domain_suffix": ["ads.example.com"], "outbound": "广告拦截" }
  ]
}
```

展开后成员为空的 `selector` / `urltest` 组会变成只含 `direct` 的选择组，保证引用它的规则仍然有效。`proxy`、`auto`、`direct`、`all` 不能用作条目标签；节点与条目同名时，节点会被改名。自定义条目 `block` 保留原名并优先匹配。没有同名条目时，在分组成员、`rules[].outbound` 或 `final` 中引用 `block` 会加入内置 `type: "block"` 出站，此时同名节点会被改名。默认 `proxy` 选择组不包含内置阻断出站。

在「JSON 订阅」页打开 **禁用默认分组**（`subJsonNoDefGrp`）后，订阅不再自动注入内置的 `proxy` 与 `auto` 出站，只保留自定义 `outbound_groups`（以及 `direct`，以及被引用时的 `block`）。启用该选项后，`proxy` 与 `auto` 不再作为保留标签或内置分组成员；未显式指定 `final` 时，`route.final` 会依次回退到第一个自定义分组、第一个代理节点或 `direct`。

</details>

## 默认安装信息

| | 默认值 |
| --- | --- |
| 面板 | 端口 `2095`，路径 `/app/` |
| 订阅 | 端口 `2096`，路径 `/sub/` |
| 用户名 / 密码 | `admin` / `admin` |

## 安装

### Linux/macOS

```sh
bash <(curl -Ls https://raw.githubusercontent.com/shenaba/2s-ui/main/install.sh)
```

语言默认跟随 `$LANG`，也可指定 `en`、`fa`、`ru`、`vi`、`zhcn`、`zhtw`：

```sh
SUI_LANG=zhcn bash <(curl -Ls https://raw.githubusercontent.com/shenaba/2s-ui/main/install.sh)
```

### Alpine Linux

Alpine 不预装 `bash` 和 `curl`，先补上；脚本会识别 Alpine 并装成 OpenRC 服务：

```sh
apk add bash curl
bash <(curl -Ls https://raw.githubusercontent.com/shenaba/2s-ui/main/install.sh)
```

### Windows

1. 从 [GitHub Releases](https://github.com/shenaba/2s-ui/releases/latest) 下载最新 Windows 版本
2. 解压 ZIP 文件
3. 以管理员身份运行 `install-windows.bat`
4. 按安装向导操作
5. 通过 http://localhost:2095/app 访问面板

### Docker

```shell
mkdir 2s-ui && cd 2s-ui
wget -q https://raw.githubusercontent.com/shenaba/2s-ui/main/docker-compose.yml
docker compose up -d
```

<details>
  <summary>不用 compose，或自行构建镜像</summary>

如果还没装 Docker：

```shell
curl -fsSL https://get.docker.com | sh
```

直接用 `docker run`：

```shell
mkdir 2s-ui && cd 2s-ui
docker run -itd --init \
    -p 2095:2095 -p 2096:2096 -p 443:443 \
    -v $PWD/db/:/app/db/ \
    -v $PWD/cert/:/root/cert/ \
    -v $PWD/acme.sh/:/root/.acme.sh/ \
    --name s-ui --restart=unless-stopped \
    ghcr.io/shenaba/2s-ui:latest
```

自行构建镜像：

```shell
git clone https://github.com/shenaba/2s-ui
docker build -t 2s-ui .
```

</details>

<details>
  <summary>安装指定历史版本、手动安装、卸载</summary>

**安装指定历史版本。** 在安装命令末尾添加版本号，例如 `v1.5.5`：

```sh
VERSION=v1.5.5 && bash <(curl -Ls https://raw.githubusercontent.com/shenaba/2s-ui/$VERSION/install.sh) $VERSION
```

**手动安装 —— Linux/macOS**

1. 根据你的系统和架构，从 GitHub 下载最新版本：[https://github.com/shenaba/2s-ui/releases/latest](https://github.com/shenaba/2s-ui/releases/latest)
2. **可选：** 获取最新的 `s-ui.sh`：[https://raw.githubusercontent.com/shenaba/2s-ui/main/s-ui.sh](https://raw.githubusercontent.com/shenaba/2s-ui/main/s-ui.sh)
3. **可选：** 将 `s-ui.sh` 复制到 `/usr/bin/s-ui`，并执行 `chmod +x /usr/bin/s-ui`
4. 解压 `s-ui` 的 tar.gz 文件到你选择的目录，并进入解压目录
5. 将 `*.service` 文件复制到 `/etc/systemd/system/`，并执行 `systemctl daemon-reload`
6. 启用自启动并启动 2S-UI 服务：`systemctl enable s-ui --now`
7. 启动 sing-box 服务：`systemctl enable sing-box --now`

**手动安装 —— Windows**

1. 从 GitHub 获取最新 Windows 版本：[https://github.com/shenaba/2s-ui/releases/latest](https://github.com/shenaba/2s-ui/releases/latest)
2. 下载对应的 Windows 安装包，例如 `s-ui-windows-amd64.zip`
3. 将 ZIP 文件解压到你选择的目录
4. 以管理员身份运行 `install-windows.bat`
5. 按安装向导操作
6. 通过 http://localhost:2095/app 访问面板

**卸载（systemd）**

```sh
sudo -i

systemctl disable s-ui  --now

rm -f /etc/systemd/system/sing-box.service
systemctl daemon-reload

rm -fr /usr/local/s-ui
rm /usr/bin/s-ui
```

**卸载（OpenRC / Alpine）**

```sh
sudo -i

rc-service s-ui stop
rc-update del s-ui default
rm -f /etc/init.d/s-ui

rm -fr /usr/local/s-ui
rm /usr/bin/s-ui
```

</details>

### 升级

有新版本会在侧边栏的版本标签上提示 —— 检查在浏览器端完成，所以面板所在的服务器访问
不了 GitHub 也会提示。Linux 上（systemd 或 Docker）点一下即可原地升级：面板会下载新
版本，用官方发布的 `SHA256SUMS` 校验，先试跑一次新二进制，再替换并重启。不用 SSH。

> Windows 上运行中的 `.exe` 无法自我替换，版本标签只会跳转到 release 页面。
> Docker 里新二进制写在容器可写层：`docker restart` 后仍在，但重建容器会退回镜像
> 自带的版本——想长期生效请拉取新镜像。

## 多节点集群

一个面板可以管理其余面板。在 **节点**（Nodes）页面填上远程 2S-UI 实例的地址和 API Token，
主控面板就会：

- **监控它** —— 5 秒一次心跳，报告每个节点为在线、离线或内核已停止（面板可达但
  sing-box 未运行）。
- **与它共享用户** —— 主控上引用了该节点入站的客户端会被下发到节点并持续同步，
  各节点的流量也会汇总回主控的计数。同步限定在 `@cluster` 分组内，因此节点自己的
  本地用户不会被动到。
- **把它的线路并入同一条订阅** —— 一条订阅链接里同时包含主控和所有绑定节点的服务器。

节点就是另一个通过 v2 API（`Token` 请求头）通信的 2S-UI 实例：无需安装 agent，节点侧
唯一要做的就是在它自己的面板里创建这个 API Token，因此已有的面板可以直接接管。从节点
采纳过来的入站在主控上是只读副本 —— 请到它所属的节点上修改。

<details>
  <summary>用 API 驱动节点同步</summary>

`POST <面板路径>apiv2/save`（面板路径默认为 `/app/`，即 `/app/apiv2/save`）只有在请求
带上 `sync=true` 时，才会触发 Web UI 那种立即下发到各节点的行为；不带该参数时，客户端
和入站的改动仍会通过每小时一次的兜底对账收敛。

`save` 的响应描述这次写了什么，而不是面板的新状态：包含 object、action 以及被改动
行的 id；当 object 为 `clients` 且动作是单条的 `new` 或 `edit` 时，还会带上完整行（含生成的
`links`）。其余数据请通过 `apiv2/clients` 等读取端点获取。

</details>

### 同步 WireGuard 路由

在主控打开**端点管理 → 同步 WireGuard 路由**，选择要更新的端点和节点。两端面板都需支持此操作，节点须使用 HTTPS 并通过受信任的证书或已配置的证书指纹验证。

两端须已存在同标签的 WireGuard 端点，指向该标签的已启用路由规则须连续排列成一组。两端规则覆盖的 `auth_user` 用户集合须相同，目标条件仅支持域名或 `ip_cidr`。节点会在原位置替换这组规则，保留本机的密钥、地址、对等端及其他端点设置。变更可能触发节点内核重启。

### 访问记录

在主控打开**访问记录**，可以按用户、部分域名或目标 IP、节点、出站和时间组合筛选。时间按浏览器所在时区显示。每条记录代表一次 TCP 连接或 UDP 会话的路由选择，连接关闭后仍可查询。一条连接可能承载多次请求，记录无法证明目标网站已响应。

勾选「隐藏疑似健康检查」后，可指定完整探测域名（默认 `www.gstatic.com`）。同一具名用户在 1 秒内通过不同入站标签访问该域名时，筛选器会隐藏这些 TCP 连接。只对符合其他筛选条件的记录进行判断。跨节点查询会在合并后的最新 2,000 条匹配记录中识别并计数。选定单个节点后可检查该节点的全部保留记录，需该节点支持此筛选。取消勾选即可重新查看原始记录。两个接口均支持 `hideHealthChecks=1&probeHost=probe.example`，`total` 为可见条数，`hiddenHealthChecks` 为隐藏条数。

访问记录默认关闭。请在主控和需要查询的节点上分别开启「设置」中的「访问记录」。每个开启记录的面板在内存中最多保留最近 24 小时的 5 万条记录，面板重启或关闭此选项会清空记录，不影响流量统计。将流量历史保留时间设为 0 会清空并停用本节点的记录，在主控上设为 0 还会停止跨节点查询。记录包含时间、用户、域名或脱敏的目标 IP 网段（/24 或 /48）、入站、出站和协议。客户端 IP、网址路径和请求内容不会写入访问记录。

若部分节点离线或版本过旧，主控会标注缺失的节点并显示其余结果。跨节点查询最多可翻阅最新的 2,000 条匹配记录。可缩小筛选范围或选定单个节点查看更多。登录后可通过 `api/accessRecords` 汇总已启用的节点。使用令牌访问 `apiv2/accessRecords` 仅返回本节点记录。

点击记录中的出站标签可设置别名。表格和筛选菜单会同时显示别名和原标签，筛选与路由仍使用原标签。别名仅保存在当前浏览器中，适用于此面板，清空访问记录后仍会保留。清空显示名称并保存即可移除别名。

## 路由与 DNS

**升级前请备份数据库。** 首次启动会把 `route.rules`、`dns.rules` 和 `dns.servers` 按原顺序迁到独立表。旧版面板无法读取这些表，回退时请同时恢复升级前的备份。遇到重复的 DNS 标签，迁移会保留第一条并记录警告。无法自动转换的旧版 DNS 服务器会保留在面板中，可能需要手动修正后内核才能启动。

规则、规则集和 DNS 服务器逐条保存。拖动规则、点击上下移或切换启用状态会立即提交。停用的规则保留原来的位置。规则集保存成功后即可在规则中引用，页面顶部的基础设置仍需单独点击「保存」。普通规则变更会热加载，已有连接继续使用原路由。涉及 FakeIP 或 TUN 路由地址集等配置时，内核仍需重启。

使用 API 时，通过 `apiv2/rules`、`apiv2/dnsrules`、`apiv2/dnsservers` 分别读取这三类数据，或读取 `apiv2/load` 的同名字段。写入仍通过 `apiv2/save`，`object` 取对应名称。编辑或删除时请回传该行的 `id` 和 `stamp`，排序时传入原顺序 `from` 和新顺序 `ids`。基础配置 `config` 保留 `route.rule_set`，不再接受上述三份列表。

## 域名与证书

TLS 相关的配置都集中在面板设置的 **域名与证书** 标签页。面板和订阅服务各自选择自己
的域名，证书路径会跟着所选域名自动确定，不用再手工填文件路径。

**🔐 域名自动申请证书（ACME / Let's Encrypt）—— 推荐。** 填写域名、填上邮箱、点击签发：
2S-UI 即自动签发并自动续期免费的 Let's Encrypt 证书，随后即可通过
`https://<你的域名>:2095/app` 访问面板。需要 TCP **80** 端口可从公网访问（HTTP-01 校验）。
ACME 仅支持 Linux，在 Windows 上会隐藏。

<details>
  <summary>签发的具体过程，以及 Docker 的 80 端口注意事项</summary>

签发底层走 **acme.sh** —— 首次使用时面板会自动帮你装好 acme.sh（以及 standalone 校验
需要的 `socat`），并自动续期：面板每小时检查一次，有证书到期就运行 `acme.sh --cron`，
所以没有 cron 守护进程的环境（Docker 镜像里就没有）也能续期，你不需要自己配任何定时任务。

校验方式默认为 **auto** —— 80 端口空闲时用 standalone，否则借用正在运行的 nginx，
必要时会在 `/etc/nginx/conf.d` 下自动补一个最小的 `server_name` 配置块。你也可以
显式指定 **standalone** 或 **nginx**。续期时证书会热加载，无需重启。

> Docker 部署映射 80 端口：docker compose 方式请取消 `docker-compose.yml` 中 `80:80`
> 那一行的注释；docker run 方式请加上 `-p 80:80`。证书保存在 `/root/cert/<域名>/` 下，
> 文件名固定为 `fullchain.pem` / `privkey.pem`，重启后保留（上面 Docker 命令里的挂载
> 正是把这个路径映射出来）。`/root/.acme.sh` 的挂载也要保留：acme.sh 的账户和续期记录都在
> 里面，没有它，重建容器后证书就无法续期。若域名/端口配置有误，会自动回退 HTTP。

</details>

<details>
  <summary>使用自备证书</summary>

自己管理的证书 —— Cloudflare 源证书、企业 CA、certbot 签出的证书 —— 可以在同一个
标签页里注册。2S-UI 会校验文件可读、私钥与证书匹配、以及证书确实覆盖该域名；随后
这个域名就能像其他域名一样在「接口」和「订阅」标签页中选用。已注册的证书会包含在
数据库备份里。

想用 Certbot 自己签发：

```bash
snap install core; snap refresh core
snap install --classic certbot
ln -s /snap/bin/certbot /usr/bin/certbot

certbot certonly --standalone --register-unsafely-without-email --non-interactive --agree-tos -d <Your Domain Name>
```

然后把签出的 `fullchain.pem` / `privkey.pem` 注册到 **域名与证书** 标签页。

</details>

<details>
  <summary>位于反向代理之后</summary>

打开 **TLS 由反向代理终止** 开关，2S-UI 会替你写好 vhost：
`/etc/nginx/conf.d/s-ui-proxy-<域名>.conf`，指向面板并带上必要的转发请求头，用
`nginx -t` 校验、reload，任何一步失败都会回滚并原样返回 nginx 自己的报错。订阅服务
也可以放在同一个反代后面。

</details>

## 通知与 Telegram 机器人

所有设置都在面板设置的 **通知** 选项卡里。打开开关、勾选事件，再至少配一个通道：

- **Telegram** —— 一个 bot token 和一个或多个 chat ID，可选走代理或自建的 Bot API 服务器。
- **Webhook** —— 每个事件投递到你自己的 URL。
- **邮件** —— 普通 SMTP。

每个通道有自己的队列，一个卡住不会拖累其他的。事件包括：节点或 sing-box 核心掉线与恢复、
出站探测 URL 失败、客户端流量耗尽或临近到期、CPU 或内存超过阈值，以及登录——成功、失败
和被封禁。阈值和"连续几次探测失败算掉线"都是同一选项卡里的设置；持续重复的状况只报一次，
之后 24 小时内不再重复。定时报告（cron 或 `@daily`）汇总面板状态，可附带一份数据库备份。

同一选项卡里的 **Telegram 机器人** 开关把上面的 chat ID 变成管理员会话，可以在手机上操作
面板：`/status`、`/nodes`、`/clients`（临近限额的客户端，或 `/clients <名称>` 搜索）、
`/online`、`/traffic`（最近 24 小时）、`/inbounds`、`/bans` 和 `/backup`。在客户端卡片上，
管理员可以把订阅或某个入站的链接以文本和二维码两种形式发出去，也可以直接从联系人里选人
完成 Telegram 绑定。绑定后的客户可以向机器人查自己的用量和链接（用他自己的语言），订阅
快用完时会直接收到通知——跟管理员收到的不是同一条消息，也不带面板主机名。其他任何人
只能得到 `/id`（自己的 Telegram ID，供管理员绑定用），看不到任何暴露面板身份的信息。

<img src="frontend/media/tgbot.jpg" width="360" alt="Telegram 机器人">

## 登录防护

三道防线，默认全部开启：

- **限速** —— 五分钟内失败五次，该身份锁定十五分钟；按来源 IP 和用户名双轴计数，换哪一边
  都换不来新额度。状态存在数据库里，重启不会清除锁定。三个数值在面板设置的 **界面**
  选项卡里，任一设为 `0` 即关闭。经反向代理时，面板只在反向代理模式开启后才从
  `X-Forwarded-For` 取客户端地址——否则所有尝试都会算到代理头上、共用一份额度。
- **两步验证** —— TOTP，兼容任何验证器 App。在 **管理员** 页面的盾牌图标处开启。密钥只在
  用它生成的验证码通过校验后才会保存，所以中途放弃的绑定不会把你锁在门外；验证器本身丢了，
  在主机上执行 `sui admin -disable-2fa` 关闭它。
- **会话作废** —— 修改密码或用户名会让之前签发的所有会话失效，包括已打开的 WebSocket 连接。

## 参与贡献

请查看 [CONTRIBUTING.md](CONTRIBUTING.md)，了解开发环境、代码规范、测试和 Pull Request 流程。

<details>
  <summary>从源码构建并运行</summary>

```shell
git clone https://github.com/shenaba/2s-ui
cd 2s-ui
./runSUI.sh
```

`build.sh` 会构建前端、把产物拷进 `web/html/` 供 `//go:embed` 使用，再带上必需的
build tags 构建二进制；`runSUI.sh` 在此之上直接把它跑起来。手动构建同样要带上那些
tags，详见 [CONTRIBUTING.md](CONTRIBUTING.md)。

</details>

<details>
  <summary>环境变量</summary>

| 变量 | 类型 | 默认值 |
| ---- | :--: | :---- |
| SUI_LOG_LEVEL | `"debug"` \| `"info"` \| `"warn"` \| `"error"` | `"info"` |
| SUI_DEBUG | `boolean` | `false` |
| SUI_DB_FOLDER | `string` | `"db"` |
| SUI_BIN_FOLDER | `string` | `"bin"` |

`SUI_BIN_FOLDER` 仅在从旧的子进程版本迁移数据库时读取；sing-box 已内嵌进二进制，
运行时不存在 `bin/` 目录。

</details>

## 特别感谢

- [@alireza0](https://github.com/alireza0)

## Stargazers over Time
[![Star History Chart](https://api.star-history.com/svg?repos=shenaba/2s-ui&type=Date)](https://star-history.com/#shenaba/2s-ui&Date)
