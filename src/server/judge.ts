import { createClient, type Client } from '@connectrpc/connect';
import { createGrpcTransport } from '@connectrpc/connect-node';
import type { JobSnapshot, RunResult } from '@/shared';
import * as pb from './judge_pb';

type JudgeClient = Client<typeof pb.JudgeService>;

let cached: JudgeClient | undefined;

function connect() {
  if (cached) return cached;
  const token = process.env.JUDGE_TOKEN ?? '';
  if (token.length < 32) throw new Error('JUDGE_TOKEN must be at least 32 characters.');
  const baseUrl = process.env.JUDGE_URL?.trim();
  if (!baseUrl) throw new Error('JUDGE_URL is required, for example https://judge.example.com.');
  const legacy = process.env.JUDGE_LEGACY_SERVICE?.trim();
  if (legacy && !/^([A-Za-z_]\w*\.)+JudgeService$/.test(legacy))
    throw new Error('JUDGE_LEGACY_SERVICE must be a fully qualified JudgeService name.');
  return (cached = createClient(
    pb.JudgeService,
    createGrpcTransport({
      baseUrl,
      defaultTimeoutMs: 10_000,
      interceptors: [
        (next) => (request) => {
          request.header.set('authorization', `Bearer ${token}`);
          if (!legacy) return next(request);
          const url = new URL(`../${legacy}/${request.method.name}`, request.url);
          return next({ ...request, url: url.href });
        },
      ],
      pingIntervalMs: 10_000,
      pingTimeoutMs: 3000,
    }),
  ));
}

const toResult = ({ cases, stdout, error }: pb.RunResult): RunResult => ({
  cases: cases.map(({ $typeName, ...test }) => test),
  stdout,
  error,
});

const toSnapshot = ({ jobId, state, result, error }: pb.JobSnapshot): JobSnapshot => ({
  jobId,
  state: pb.JobState[state].toLowerCase() as JobSnapshot['state'],
  result: result && toResult(result),
  error,
});

export const judge = {
  run: async (request: Parameters<JudgeClient['run']>[0], signal: AbortSignal) =>
    toResult(await connect().run(request, { timeoutMs: 40_000, signal })),
  submit: async (request: Parameters<JudgeClient['submit']>[0]) => toSnapshot(await connect().submit(request)),
  getJob: async (jobId: string, signal: AbortSignal) =>
    toSnapshot(await connect().getJob({ jobId }, { timeoutMs: 5000, signal })),
  cancelJob: async (jobId: string) => toSnapshot(await connect().cancelJob({ jobId })),
};
