# 编译容器使用说明

为了不往 Mac 宿主机安装 Go、Bun 等开发工具和全局依赖，本项目的后端与前端编译、类型检查、单测全部放在 Docker 容器（OrbStack）里执行。源码以只读方式挂载进容器，编译完成后容器自动销毁（`--rm`），**不会在宿主机项目目录里留下 `node_modules`、`dist` 或二进制产物**。

---

## 一、前提条件

确保本机 OrbStack 已启动：

```bash
orb start
```

---

## 二、使用的镜像与缓存卷（与 `Dockerfile` 一致）

| 用途 | 镜像 | 独立缓存卷（仅存在于 Docker 内部） |
| :--- | :--- | :--- |
| Go 后端编译 / 测试 | `golang:1.26.10-alpine` | `newapi-go-pkg-cache`（Go 依赖包）、`newapi-go-build-cache`（编译缓存） |
| 前端类型检查 / 构建 | `oven/bun:1.4.4` | `newapi-bun-cache`（Bun 依赖缓存） |

- 首次运行会自动拉取镜像并下载依赖，后续重复运行会复用上面的缓存卷，速度会快很多。
- 所有缓存都在 Docker 内部命名卷里，不写入宿主机 `~/go`、`~/.bun` 或项目目录。

---

## 三、常用编译验证命令

所有命令均在仓库根目录（`newapi-diagnostic/`）执行。

### 1. 后端编译 + 静态检查（Go）

同时验证 4 个 Go 模块（主模块 + `relaykit/`、`tokenkit/`、`pluginkit/`），与 `.github/workflows/ci.yml` 对齐：

```bash
docker run --rm \
  -v "$(pwd)":/build:ro \
  -v newapi-go-pkg-cache:/go/pkg/mod \
  -v newapi-go-build-cache:/root/.cache/go-build \
  -w /build \
  -e GO111MODULE=on -e CGO_ENABLED=0 -e GOWORK=off -e GOEXPERIMENT=greenteagc \
  golang:1.26.10-alpine \
  sh -c '
    set -e
    (cd /build/relaykit && go vet ./... && go build ./...)
    (cd /build/tokenkit && go vet ./... && go build ./...)
    (cd /build/pluginkit && go vet ./... && go build ./...)
    go vet ./model/... ./middleware/... ./setting/ratio_setting/... ./relay/helper/... ./service/... ./controller/... ./router/...
    go build ./model/... ./middleware/... ./setting/ratio_setting/... ./relay/helper/... ./service/... ./controller/... ./router/...
  '
```

如果需要跑指定包的单元测试（例如测试倍率匹配逻辑）：

```bash
docker run --rm \
  -v "$(pwd)":/build:ro \
  -v newapi-go-pkg-cache:/go/pkg/mod \
  -v newapi-go-build-cache:/root/.cache/go-build \
  -w /build \
  -e GO111MODULE=on -e CGO_ENABLED=0 -e GOWORK=off -e GOEXPERIMENT=greenteagc \
  golang:1.26.10-alpine \
  go test -v ./setting/ratio_setting/...
```

### 2. 前端类型检查 + 单测 + 生产构建（Bun）

将 `web/` 只读挂载后复制到容器内存 `/tmp/web` 中执行（同时只读挂载 `pkg/` 供计费表达式单测读取共享测试夹具），宿主机 `web/` 目录保持干净：

```bash
docker run --rm \
  -v "$(pwd)/web":/src/web:ro \
  -v "$(pwd)/pkg":/tmp/pkg:ro \
  -v "$(pwd)/VERSION":/src/VERSION:ro \
  -v newapi-bun-cache:/root/.bun/install/cache \
  -w /tmp/web \
  oven/bun:1.4.4 \
  sh -c '
    set -e
    cp -a /src/web/. /tmp/web/
    cp /src/VERSION /tmp/VERSION
    bun install --frozen-lockfile
    bun check -b
    bun run test
    DISABLE_ESLINT_PLUGIN="true" VITE_REACT_APP_VERSION=$(cat /tmp/VERSION) bun run build
  '
```

### 3. 打包完整可运行镜像

验证无误后，用根目录 `Dockerfile` 打出完整镜像（包含前端产物与后端二进制）：

```bash
docker build -t newapi-diagnostic:v1.0.0-rc.52 .
```

---

## 四、查看占用与彻底清理

### 查看编译镜像和缓存卷占用

```bash
docker images | grep -E "golang|oven/bun|newapi-diagnostic"
docker system df -v
```

### 只清理编译缓存卷（保留运行镜像）

```bash
docker volume rm newapi-go-pkg-cache newapi-go-build-cache newapi-bun-cache
```

### 连编译基础镜像一起清理

```bash
docker rmi golang:1.26.10-alpine oven/bun:1.4.4
docker builder prune
```
