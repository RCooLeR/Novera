/**
 * Small monotonic generation gate for async UI work. Starting a request makes
 * every older lease obsolete; invalidation also prevents an in-flight request
 * from committing after unmount or a resource replacement.
 */
export class LatestRequest {
  private generation = 0;
  private cancelCurrent?: () => void;

  begin(): number {
    this.invalidate();
    return this.generation;
  }

  isCurrent(generation: number): boolean {
    return generation === this.generation;
  }

  // Stop the actual bridge work when possible. The generation check remains
  // authoritative even if cancellation fails or the response has already left Go.
  async track<T>(generation: number, request: PromiseLike<T> & { cancel?: () => unknown }): Promise<T> {
    if (this.isCurrent(generation) && request.cancel) {
      this.cancelCurrent = () => {
        try {
          void Promise.resolve(request.cancel?.()).catch(() => undefined);
        } catch {
          // A closed bridge can reject cancellation synchronously.
        }
      };
    }
    try {
      return await request;
    } finally {
      if (this.isCurrent(generation)) this.cancelCurrent = undefined;
    }
  }

  invalidate(): void {
    this.generation++;
    const cancel = this.cancelCurrent;
    this.cancelCurrent = undefined;
    cancel?.();
  }
}
