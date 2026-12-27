import assert from 'node:assert/strict';
import { Console } from 'node:console';
import { writeFile } from 'node:fs/promises';
import { Writable } from 'node:stream';
import { json } from 'node:stream/consumers';
import { build } from 'esbuild';
import express from 'express';
import { newDb } from 'pg-mem';
import request from 'supertest';

const MAX_OUTPUT = 16 * 1024;
const bounded = (value, limit = 4000) => String(value).slice(0, limit);
const errorText = (error, fallback = 'Runtime error') => bounded(error?.message ?? error) || fallback;
const namedExports = (...names) =>
  names.map((name) => `export const ${name} = globalThis.__fixtures.${name};`).join('\n');
const fixtureModules = {
  './db.js': namedExports('pool', 'withDatabaseClient'),
  './auth.js': namedExports('hashPassword', 'comparePassword', 'signToken', 'verifyToken'),
  './users.js': namedExports('insertUser', 'findUserByEmail'),
  axios: 'export default globalThis.__fixtures.axios;',
};

const scaffoldDependencies = {
  name: 'scaffold-dependencies',
  setup(builder) {
    builder.onResolve({ filter: /.*/ }, ({ path, importer }) => {
      if (!importer.includes('candidate.')) return;
      if (Object.hasOwn(fixtureModules, path)) return { path, namespace: 'fixture' };
      if (path === 'express') return { path: import.meta.resolve('express'), external: true };
      const text = `Import ${JSON.stringify(path)} is not provided in this exercise sandbox.`;
      return { errors: [{ text }] };
    });

    builder.onLoad({ filter: /.*/, namespace: 'fixture' }, ({ path }) => {
      return { contents: fixtureModules[path] };
    });
  },
};

async function compile(code, spec) {
  const result = await build({
    stdin: {
      contents: `${code}\nexport { ${spec.entryPoint} as __candidate };`,
      sourcefile: 'candidate.js',
      loader: 'js',
      resolveDir: '/opt/runner',
    },
    bundle: true,
    write: false,
    platform: 'node',
    format: 'esm',
    target: 'node22',
    logLevel: 'silent',
    define: { 'process.env.NODE_ENV': '"development"' },
    plugins: [scaffoldDependencies],
  });
  return result.outputFiles[0].text;
}

async function gradeSubmission({ spec, code, mode }) {
  const started = performance.now();
  let stdout = '';
  let failure;
  const capture = new Writable({
    write(chunk, _encoding, done) {
      if (stdout.length < MAX_OUTPUT) stdout += bounded(chunk, MAX_OUTPUT - stdout.length);
      done();
    },
  });
  globalThis.console = new Console({ stdout: capture });
  const results = [];
  try {
    const tests = mode === 'example' ? spec.cases.slice(0, 1) : spec.cases;
    const compiled = await compile(code, spec);
    for (const [index, test] of tests.entries()) {
      const result = { name: test.name, input: bounded(test.input), expected: bounded(test.expected) };
      try {
        const url = new URL(`file:///work/candidate-${index}.mjs`);
        await writeFile(url, compiled, { flag: 'wx', mode: 0o600 });
        const outcome = await gradeCase(spec, test, url);
        results.push({ ...result, ...outcome });
      } catch (error) {
        results.push({ ...result, passed: false, error: errorText(error) });
      }
    }
  } catch (error) {
    failure = errorText(error);
  }
  return { cases: results, stdout, durationMs: Math.round(performance.now() - started), error: failure };
}

function response() {
  return {
    statusCode: 200,
    headersSent: false,
    body: undefined,
    ended: false,
    writes: 0,
    status(code) {
      this.statusCode = code;
      return this;
    },
    json(value) {
      this.body = value;
      this.writes++;
      return this;
    },
    end() {
      this.ended = true;
      this.writes++;
      return this;
    },
  };
}

function deadline(promise) {
  const timeout = new Promise((_, reject) => {
    const timer = setTimeout(() => {
      reject(new Error('Operation did not complete.'));
    }, 1500);

    timer.unref();
  });

  return Promise.race([promise, timeout]);
}

async function fixtureDatabase() {
  const db = newDb();
  db.public.none(`
    CREATE TABLE products (
      id serial PRIMARY KEY,
      name text NOT NULL,
      price float NOT NULL,
      created_at timestamp NOT NULL DEFAULT now()
    );

    CREATE TABLE users (
      id serial PRIMARY KEY,
      email text UNIQUE NOT NULL,
      password_hash text NOT NULL
    );
  `);
  const { Pool } = db.adapters.createPg();
  const actualPool = new Pool();
  const products = [];
  for (let id = 1; id <= 45; id++) {
    const name = id === 7 ? 'Tea' : 'Product ' + String(46 - id).padStart(2, '0');
    const price = id === 7 ? 4.5 : id / 2;
    products.push({ id, name, price });
    await actualPool.query('INSERT INTO products (name, price, created_at) VALUES ($1,$2,$3)', [
      name,
      price,
      new Date(Date.UTC(2026, 0, id)),
    ]);
  }
  const queries = [];
  const pool = {
    query: async (sql, params) => {
      queries.push({ sql, params });
      return actualPool.query(sql, params);
    },
  };
  return { pool, actualPool, products, queries };
}

const deferred = () => Promise.withResolvers();
const helpers = { assert, express, request, response, deferred, deadline };

function loadSpecFunction(source) {
  const createFunction = new Function(...Object.keys(helpers), `return (${source});`);
  return createFunction(...Object.values(helpers));
}

async function checkBehavior(check, context) {
  try {
    await check(context);
    return { passed: true, actual: 'All behavioral checks passed.' };
  } catch (error) {
    if (!(error instanceof assert.AssertionError)) throw error;
    return {
      passed: false,
      actual: errorText(error, 'Behavior check did not pass'),
    };
  }
}

async function gradeCase(spec, test, url) {
  const calls = [];
  const context = {
    variant: test.variant,
    fixtures: {},
    calls,
    res: response(),
    next: (error) => calls.push(error ?? 'next'),
  };
  if (spec.database) {
    context.database = await fixtureDatabase();
    context.fixtures.pool = context.database.pool;
  }
  try {
    if (spec.fixtures) {
      const setupFixtures = loadSpecFunction(spec.fixtures);
      await setupFixtures(context);
    }
    globalThis.__fixtures = context.fixtures;
    const { __candidate: candidate } = await import(url.href);
    if (typeof candidate !== 'function') throw new TypeError('The requested function must exist.');
    if (!spec.check) throw new Error('No backend behavioral check exists.');
    const check = loadSpecFunction(spec.check);
    return await checkBehavior(check, { ...context, candidate });
  } finally {
    delete globalThis.__fixtures;
    await context.database?.actualPool.end();
  }
}

let result;
try {
  result = await gradeSubmission(await json(process.stdin));
} catch (error) {
  result = { cases: [], stdout: '', durationMs: 0, error: errorText(error) };
}
process.stdout.write(JSON.stringify(result), () => {
  process.exit(0);
});
