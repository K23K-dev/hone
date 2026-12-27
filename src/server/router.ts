import { Code, ConnectError } from '@connectrpc/connect';
import { Hono } from 'hono';
import { z, ZodError } from 'zod';
import { MAX_CODE_CHARACTERS } from '@/shared';
import { readCatalog, readProgress } from './db';
import { judge } from './judge';

const jobId = z.uuid();
const execution = { problemId: z.string().trim().min(1), code: z.string().max(MAX_CODE_CHARACTERS) };
const ExecutionRequest = z.discriminatedUnion('mode', [
  z.object({ ...execution, mode: z.literal('example') }),
  z.object({ ...execution, mode: z.literal('submit'), submissionId: jobId }),
]);

export const router = new Hono().basePath('/api');

router.use(async (c, next) => {
  const site = c.req.header('sec-fetch-site') ?? 'same-origin';
  if (c.req.method !== 'GET' && site !== 'same-origin')
    return c.json({ error: 'Changes must come from the app itself.' }, 403);
  await next();
});

router.get('/catalog', async (c) => c.json(await readCatalog()));
router.get('/progress', async (c) => c.json(await readProgress()));

router.post('/run', async (c) => {
  const input = ExecutionRequest.parse(await c.req.json());
  return input.mode === 'submit'
    ? c.json(await judge.submit(input), 202)
    : c.json(await judge.run(input, c.req.raw.signal));
});
router.get('/jobs/:id', async (c) => c.json(await judge.getJob(jobId.parse(c.req.param('id')), c.req.raw.signal)));
router.post('/jobs/:id/cancel', async (c) => c.json(await judge.cancelJob(jobId.parse(c.req.param('id')))));

const STATUSES: Partial<Record<Code, 404 | 409 | 429>> = {
  [Code.NotFound]: 404,
  [Code.FailedPrecondition]: 409,
  [Code.ResourceExhausted]: 429,
};

router.onError((error, c) => {
  if (error instanceof ZodError || error instanceof SyntaxError)
    return c.json({ error: 'The request is invalid.' }, 400);
  if (error instanceof ConnectError) {
    const status = STATUSES[error.code];
    const message = status ? error.rawMessage : 'The judge is unavailable. Try again shortly.';
    return c.json({ error: message }, status ?? 503);
  }
  console.error(error);
  return c.json({ error: 'The server is temporarily unavailable. Try again shortly.' }, 503);
});
