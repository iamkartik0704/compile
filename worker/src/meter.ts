import { DurableObject } from "cloudflare:workers";
import type { Env } from "./protocol.ts";

const DAY = 86_400_000;
const KV_WRITE_INTERVAL = 1250;
const KV_RETRY = 5000;
const RETENTION_DAYS = 8;

export type Claim = { id: string; userId: string; quota: number; slots: number; timeout: number };
export type MeterResult = "ok" | "quota" | "busy" | "lost";
type Lease = { user_id: string; day: number; reserved: number | null; quota: number };
type Totals = { user_id: string; day: number; used: number };

export class InferenceMeter extends DurableObject<Env> {
  private readonly sql = this.ctx.storage.sql;

  constructor(ctx: DurableObjectState, env: Env) {
    super(ctx, env);
    this.sql.exec(`
      CREATE TABLE IF NOT EXISTS totals (
        user_id TEXT NOT NULL, day INTEGER NOT NULL, used INTEGER NOT NULL,
        sync_at INTEGER, PRIMARY KEY(user_id, day)
      );
      CREATE TABLE IF NOT EXISTS leases (
        id TEXT PRIMARY KEY, user_id TEXT NOT NULL UNIQUE, day INTEGER NOT NULL,
        quota INTEGER NOT NULL, expires INTEGER NOT NULL, reserved INTEGER
      );
    `);
  }

  private record(user: string, day: number, tokens: number, now: number) {
    if (tokens === 0) return;
    this.sql.exec(`
      INSERT INTO totals VALUES (?, ?, ?, ?)
      ON CONFLICT(user_id, day) DO UPDATE SET
        used = used + excluded.used, sync_at = COALESCE(sync_at, excluded.sync_at)
    `, user, day, tokens, now + KV_WRITE_INTERVAL);
  }

  private expire(now: number) {
    // If a Worker disappeared after setting a hold, conservatively charge the hold.
    for (const lease of this.sql.exec<Lease>(
      "DELETE FROM leases WHERE expires <= ? RETURNING user_id, day, quota, reserved", now,
    ).toArray()) {
      this.record(lease.user_id, lease.day, lease.reserved ?? 0, now);
    }
  }

  private used(user: string, day: number) {
    return this.sql.exec<{ used: number }>(
      "SELECT used FROM totals WHERE user_id = ? AND day = ?", user, day,
    ).toArray()[0]?.used ?? 0;
  }

  private claim(command: Claim, now: number): MeterResult {
    const day = Math.floor(now / DAY);
    if (this.used(command.userId, day) >= command.quota) return "quota";
    const { count } = this.sql.exec<{ count: number }>("SELECT COUNT(*) AS count FROM leases").one();
    if (count >= command.slots ||
        this.sql.exec("SELECT 1 FROM leases WHERE user_id = ?", command.userId).toArray().length) {
      return "busy";
    }
    this.sql.exec("INSERT INTO leases VALUES (?, ?, ?, ?, ?, NULL)",
      command.id, command.userId, day, command.quota, now + command.timeout + 45_000);
    return "ok";
  }

  private hold(id: string, reserved: number): MeterResult {
    const lease = this.sql.exec<Lease>("SELECT * FROM leases WHERE id = ?", id).toArray()[0];
    if (!lease || lease.reserved !== null) return "lost";
    if (this.used(lease.user_id, lease.day) + reserved > lease.quota) {
      this.sql.exec("DELETE FROM leases WHERE id = ?", id);
      return "quota";
    }
    this.sql.exec("UPDATE leases SET reserved = ? WHERE id = ?", reserved, id);
    return "ok";
  }

  private finish(id: string, total: number | null, now: number) {
    const lease = this.sql.exec<Lease>("DELETE FROM leases WHERE id = ? RETURNING *", id).toArray()[0];
    // The delete makes retries idempotent. Null represents unknown rather than zero usage.
    if (lease?.reserved != null) this.record(lease.user_id, lease.day, total ?? lease.reserved, now);
  }

  private async schedule() {
    const alarm = await this.ctx.storage.getAlarm();
    const { next } = this.sql.exec<{ next: number | null }>(`
      SELECT MIN(at) AS next FROM (
        SELECT MIN(expires) AS at FROM leases
        UNION ALL SELECT MIN(sync_at) FROM totals
        UNION ALL SELECT MIN((day + ?) * ?) FROM totals WHERE sync_at IS NULL
      )
    `, RETENTION_DAYS, DAY).one();
    if (next !== null && (alarm === null || next < alarm)) {
      await this.ctx.storage.setAlarm(Math.max(Date.now() + 1, next));
    }
  }

  async fetch(request: Request): Promise<Response> {
    const action = new URL(request.url).pathname;
    const result = await request.json<Claim & { reserved: number; total: number | null }>();
    const now = Date.now();
    const outcome = this.ctx.storage.transactionSync((): MeterResult => {
      this.expire(now);
      switch (action) {
        case "/claim": return this.claim(result, now);
        case "/hold": return this.hold(result.id, result.reserved);
        case "/finish": this.finish(result.id, result.total, now); return "ok";
        default: return "lost";
      }
    });
    await this.schedule();
    return Response.json(outcome, { headers: { "Cache-Control": "no-store" } });
  }

  async alarm(): Promise<void> {
    const now = Date.now();
    this.ctx.storage.transactionSync(() => {
      this.expire(now);
      this.sql.exec("DELETE FROM totals WHERE sync_at IS NULL AND day <= ?", Math.floor(now / DAY) - RETENTION_DAYS);
    });
    const pending = this.sql.exec<Totals>(
      "SELECT user_id, day, used FROM totals WHERE sync_at <= ? ORDER BY sync_at LIMIT 50", now,
    ).toArray();
    for (const row of pending) {
      const date = new Date(row.day * DAY).toISOString().slice(0, 10);
      try {
        await this.env.USERS_KV.put("usage:" + row.user_id + ":" + date, String(row.used), {
          expirationTtl: RETENTION_DAYS * DAY / 1000,
        });
        // Another settlement can arrive while the KV request is in flight.
        this.sql.exec(`
          UPDATE totals SET sync_at = CASE WHEN used = ? THEN NULL ELSE ? END
          WHERE user_id = ? AND day = ?
        `, row.used, Date.now() + KV_WRITE_INTERVAL, row.user_id, row.day);
      } catch {
        this.sql.exec("UPDATE totals SET sync_at = ? WHERE user_id = ? AND day = ?",
          Date.now() + KV_RETRY, row.user_id, row.day);
      }
    }
    await this.schedule();
  }
}

export async function meter(
  stub: DurableObjectStub,
  method: "claim" | "hold" | "finish",
  detail: Claim | { id: string; reserved: number } | { id: string; total: number | null },
): Promise<MeterResult> {
  const reply = await stub.fetch("https://meter.internal/" + method, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(detail),
  });
  if (!reply.ok) throw new Error("Meter request failed.");
  return reply.json<MeterResult>();
}
