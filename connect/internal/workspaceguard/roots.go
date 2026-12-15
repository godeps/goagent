// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Saker AI contributors

// Package workspaceguard resolves local directories before every use.
package workspaceguard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// 哨兵错误：调用方用 errors.Is 判别拒绝原因，恒定文案进入错误信息。
var (
	// ErrOutsideRoots 表示待授权路径全链解析后的真实路径不在任何授权根内
	// （含 symlink 逃逸与 ../ 越界）。
	ErrOutsideRoots = errors.New("workspaceguard: 路径不在授权工作区根内")
	// ErrNoRoots 表示未配置任何授权根：拒绝一切路径（fail-closed）。
	ErrNoRoots = errors.New("workspaceguard: 未配置授权工作区根，拒绝一切路径")
	// ErrNotDirectory 表示授权范围内的路径经 Stat 复核不是现有目录。
	ErrNotDirectory = errors.New("workspaceguard: 授权路径不是现有目录")
	// ErrRootNotDirectory 表示构造时传入的授权根无法解析为现有目录。
	ErrRootNotDirectory = errors.New("workspaceguard: 授权根必须是现有目录")
)

// Roots 是规范化后的授权工作区根集合。零值（未配置根）在 Authorize 中
// 拒绝一切路径（fail-closed）。构造后不可变，可安全并发读。
type Roots struct {
	roots []string
}

// NewRoots 构造授权根集合：每个根经 canonicalize 规范化（Abs→EvalSymlinks
// →Abs）且必须是现有目录，保留传入顺序（含重复项，与 workbench 原有
// 逐根规范化行为一致）。空输入合法——得到零值集合，Authorize 拒绝一切。
//
// 失败形态：根路径解析失败时原样返回底层错误（fail-closed，不回退原路径，
// 供调用方透传）；不是现有目录时包装 ErrRootNotDirectory 哨兵。
func NewRoots(roots ...string) (Roots, error) {
	canonical := make([]string, 0, len(roots))
	for _, root := range roots {
		real, err := canonicalize(root)
		if err != nil {
			return Roots{}, err
		}
		info, err := os.Stat(real)
		if err != nil || !info.IsDir() {
			return Roots{}, fmt.Errorf("%w: %s", ErrRootNotDirectory, root)
		}
		canonical = append(canonical, real)
	}
	return Roots{roots: canonical}, nil
}

// List 返回规范化后的授权根（构造顺序，副本不与内部状态共享底层数组）。
func (r Roots) List() []string { return slices.Clone(r.roots) }

// Authorize 授权工作区路径（fail-closed），返回全链解析后的 canonical
// 真实路径。调用方必须以返回值（而非原始 path）作为进程工作目录
// （cmd.Dir）——这是 TOCTOU 的核心缓解，见包注释。
//
// 判定顺序：空根集合 → ErrNoRoots；解析失败 → 底层错误原样返回（拒绝）；
// 真实路径不在任何根内 → ErrOutsideRoots（文案含被拒路径摘要）；Stat
// 复核失败 → 底层错误原样返回；不是目录 → ErrNotDirectory。全部通过才
// 返回 canonical 路径。
func (r Roots) Authorize(path string) (string, error) {
	if len(r.roots) == 0 {
		return "", fmt.Errorf("%w: 拒绝路径 %q", ErrNoRoots, path)
	}
	canonical, err := canonicalize(path)
	if err != nil {
		return "", err
	}
	if !r.contains(canonical) {
		return "", fmt.Errorf("%w: 路径 %q", ErrOutsideRoots, canonical)
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: 路径 %q", ErrNotDirectory, canonical)
	}
	return canonical, nil
}

// contains 报告已规范化的路径是否落在某授权根内（含根本身）。判定与
// workbench 原 validateCWD 同口径：filepath.Rel 后 rel == "."（根本身）或
// filepath.IsLocal（无 .. 前缀，即子树内）。
func (r Roots) contains(canonical string) bool {
	for _, root := range r.roots {
		rel, err := filepath.Rel(root, canonical)
		if err == nil && (rel == "." || filepath.IsLocal(rel)) {
			return true
		}
	}
	return false
}

// canonicalize 返回路径的真实路径：Abs→EvalSymlinks→再 Abs。相对路径先
// 按进程 CWD 解析成绝对路径再走同一口径。任一步失败返回错误（fail-closed，
// 绝不回退原始路径或部分解析结果）。
func canonicalize(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	return filepath.Abs(real)
}
