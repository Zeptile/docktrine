import { test } from "node:test";
import assert from "node:assert/strict";
import { appKind, containerKind, imageKind, imagesOf } from "./appKind.ts";

test("an image's name says what it is", () => {
  for (const [image, kind] of [
    ["postgres:17", "database"], ["docker.io/library/postgres:16-alpine", "database"], ["postgis/postgis:16-3.4", "database"], ["bitnami/postgresql@sha256:ab", "database"], ["localhost:5000/postgres16", "database"],
    ["clickhouse/clickhouse-server:25.3", "database"], ["redis:7.4-alpine", "cache"], ["valkey/valkey", "cache"], ["prometheuscommunity/postgres-exporter", "monitoring"],
    ["louislam/uptime-kuma:2", "monitoring"], ["n8nio/n8n:2.49.8", "automation"], ["gitea/gitea:28.4.0", "git"], ["requarks/wiki:2.5", "docs"], ["nginx:alpine", "proxy"], ["ghcr.io/immich-app/immich-server", "photos"],
    ["minio/minio", "storage"], ["registry.example.com/team/shop-web:1", "shop"], ["ghcr.io/home-assistant/home-assistant", "home"],
    // The registry and the tag don't count
    ["redis.example.com/acme/thing:postgres", undefined], ["acme/thing", undefined], ["", undefined],
  ] as const) assert.equal(imageKind(image), kind, image);
});

test("a stack is its app, not its database", () => {
  assert.equal(appKind("stats", "postgres:15-alpine, ghcr.io/umami-software/umami:3.5.0"), "analytics");
  assert.equal(appKind("acme", "acme/thing, postgres:17, redis:7"), "app");
  assert.equal(appKind("shop", "acme/thing, postgres:17"), "shop");
  assert.equal(appKind("shop", "postgres:17, redis:7"), "database");
  assert.equal(appKind("shop", "acme/api:1, acme/worker:1"), "shop");
  assert.equal(appKind("acme", "acme/api:1"), "code");
});

test("without a known image, the name decides", () => {
  assert.equal(appKind("status-page", "acme/thing"), "monitoring");
  assert.equal(appKind("main-db"), "database");
  assert.equal(appKind("thing"), "app");
  assert.equal(appKind("shopify-sync"), "app");
  assert.equal(containerKind("acme/thing", "worker"), "worker");
});

test("an app without its environment uses production's images", () => {
  const all = { "a/dev": "x", "a/production": "y", "ab/dev": "z" };
  assert.deepEqual([imagesOf(all, "a"), imagesOf(all, "a/dev"), imagesOf(all, "ab"), imagesOf(all, "c"), imagesOf(all, "a/no")], ["y", "x", "z", "", ""]);
});
