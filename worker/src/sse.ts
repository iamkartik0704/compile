import { usage } from "./protocol.ts";

const MAX_EVENT = 65_536;

// The bytes sent to the client are never reconstructed from the parsed events.
export class SSEUsage {
  private readonly decoder = new TextDecoder();
  private line = "";
  private data = "";
  private discard = false;
  private afterCR = false;
  total: number | undefined;

  push(chunk: Uint8Array) {
    this.scan(this.decoder.decode(chunk, { stream: true }));
  }

  private scan(text: string) {
    let start = 0;
    for (let i = 0; i < text.length; i++) {
      const character = text[i];
      if (this.afterCR) {
        this.afterCR = false;
        if (character === "\n") { start = i + 1; continue; }
      }
      if (character !== "\r" && character !== "\n") continue;
      this.append(text.slice(start, i));
      this.consumeLine();
      this.afterCR = character === "\r";
      start = i + 1;
    }
    this.append(text.slice(start));
  }

  private append(text: string) {
    if (this.line.length + text.length > MAX_EVENT) {
      this.discard = true;
      this.line = " "; // Distinguish an oversized line from an empty event delimiter.
    } else if (!this.discard || text.length > 0) {
      this.line += text;
    }
  }

  private consumeLine() {
    if (this.line === "") {
      if (!this.discard && this.data && this.data !== "[DONE]") {
        try {
          this.total = usage(JSON.parse(this.data)) ?? this.total;
        } catch { /* A malformed event does not provide accounting evidence. */ }
      }
      this.data = "";
      this.discard = false;
    } else if (!this.discard && this.line.startsWith("data:")) {
      const part = this.line.slice(5).replace(/^ /, "");
      if (this.data.length + part.length + 1 > MAX_EVENT) this.discard = true;
      else this.data += (this.data ? "\n" : "") + part;
    }
    this.line = "";
  }
}

export function relayStream(
  upstream: ReadableStream<Uint8Array>,
  signal: AbortSignal,
  settle: (total: number | undefined) => Promise<void>,
) {
  const reader = upstream.getReader();
  const reporter = new SSEUsage();
  let closed = false;
  let controller: ReadableStreamDefaultController<Uint8Array>;
  let done!: () => void;
  const settled = new Promise<void>(resolve => { done = resolve; });

  function complete() {
    if (closed) return;
    closed = true;
    signal.removeEventListener("abort", abort);
    // Cancellation or a missing usage event is handled by the caller's reservation policy.
    void settle(reporter.total).catch(() => {
      console.error("Streaming usage settlement failed; the meter will reconcile the hold.");
    }).finally(done);
  }

  function abort() {
    if (closed) return;
    void reader.cancel(signal.reason).catch(() => {});
    controller.error(signal.reason);
    complete();
  }

  const body = new ReadableStream<Uint8Array>({
    start(output) {
      controller = output;
      if (signal.aborted) abort();
      else signal.addEventListener("abort", abort, { once: true });
    },
    async pull(output) {
      try {
        const result = await reader.read();
        if (closed) return;
        if (result.done) {
          output.close();
          complete();
          reader.releaseLock();
        } else {
          output.enqueue(result.value);
          reporter.push(result.value);
        }
      } catch (error) {
        if (closed) return;
        output.error(error);
        complete();
      }
    },
    cancel(reason) {
      const cancellation = reader.cancel(reason).catch(() => {});
      complete();
      return cancellation;
    },
  });
  return { body, settled };
}
