#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""pack-dist-plugins.py —— 从 plugins/<name>/ 生成随包商业插件 zip。

为什么需要它：
  deploy/Dockerfile.authcenter 会把 dist-plugins/ 打进镜像，授权中心启动时
  用 -seed-plugins 幂等上架。镜像构建必须能从仓库自包含地拿到这些包，
  不能依赖开发机上的散落产物。

它只做打包，不做签名：
  授权中心启动播种时用自己的 Ed25519 私钥对包内 manifest.json 原始字节签字，
  私钥不出服务端 —— 这正是 docs/PLUGIN-DISTRIBUTION.md 的既定边界。
  需要离线分发给第三方的签名包仍用 prism-pack（plugin-tools）。

用法：
  python3 scripts/pack-dist-plugins.py                # 打包 plugins/ 下全部插件
  python3 scripts/pack-dist-plugins.py guard-audit    # 只打包指定插件
"""

import json
import os
import sys
import zipfile

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
PLUGINS_DIR = os.path.join(ROOT, "plugins")
OUT_DIR = os.path.join(ROOT, "dist-plugins")

# 不进包的内容：版本控制、签名旁路文件、以及打包输出自身。
EXCLUDE_DIRS = {".git", "node_modules", "__pycache__"}
EXCLUDE_EXT = {".sig", ".sha256"}


def collect(plugin_dir):
    """返回待打包的 (绝对路径, 包内相对路径) 列表，保持稳定字典序。"""
    items = []
    for base, dirs, files in os.walk(plugin_dir):
        dirs[:] = sorted(d for d in dirs if d not in EXCLUDE_DIRS)
        for name in sorted(files):
            if os.path.splitext(name)[1] in EXCLUDE_EXT:
                continue
            full = os.path.join(base, name)
            rel = os.path.relpath(full, plugin_dir).replace(os.sep, "/")
            items.append((full, rel))
    items.sort(key=lambda x: x[1])
    return items


def pack_one(name):
    plugin_dir = os.path.join(PLUGINS_DIR, name)
    manifest_path = os.path.join(plugin_dir, "manifest.json")
    if not os.path.isfile(manifest_path):
        print("跳过 %s：缺少 manifest.json" % name, file=sys.stderr)
        return None
    with open(manifest_path, "r", encoding="utf-8") as f:
        manifest = json.load(f)
    version = str(manifest.get("version", "")).lstrip("v")
    if not version:
        print("跳过 %s：manifest 缺少 version" % name, file=sys.stderr)
        return None

    os.makedirs(OUT_DIR, exist_ok=True)
    out_path = os.path.join(OUT_DIR, "%s-%s.zip" % (name, version))

    # manifest.json 必须是包根第一条，且写入的就是磁盘上的原始字节（不做重新序列化），
    # 否则授权中心播种时的验签对象与包内文件对不上。
    with open(manifest_path, "rb") as f:
        raw_manifest = f.read()

    with zipfile.ZipFile(out_path, "w", zipfile.ZIP_DEFLATED) as zf:
        info = zipfile.ZipInfo("manifest.json")
        info.compress_type = zipfile.ZIP_DEFLATED
        info.external_attr = 0o644 << 16
        zf.writestr(info, raw_manifest)
        for full, rel in collect(plugin_dir):
            if rel == "manifest.json":
                continue
            zf.write(full, rel)

    size = os.path.getsize(out_path)
    print("%-16s v%-8s %10d 字节  %s" % (name, version, size, os.path.relpath(out_path, ROOT)))
    return out_path


def main(argv):
    targets = argv[1:]
    if not targets:
        if not os.path.isdir(PLUGINS_DIR):
            print("插件目录不存在：%s" % PLUGINS_DIR, file=sys.stderr)
            return 1
        targets = sorted(
            d for d in os.listdir(PLUGINS_DIR)
            if os.path.isdir(os.path.join(PLUGINS_DIR, d))
            and os.path.isfile(os.path.join(PLUGINS_DIR, d, "manifest.json"))
        )
    if not targets:
        print("没有可打包的插件", file=sys.stderr)
        return 1
    built = [p for p in (pack_one(n) for n in targets) if p]
    print("共生成 %d 个插件包到 dist-plugins/" % len(built))
    return 0 if built else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv))