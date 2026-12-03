import { test } from "vitest";
import assert from 'node:assert/strict';

import { formatByteSize } from '../src/utils/programUpdate.js';

test('formatByteSize formats readable binary units', () => {
  assert.equal(formatByteSize(512), '512 B');
  assert.equal(formatByteSize(2048), '2.0 KB');
  assert.equal(formatByteSize(15.5 * 1024 * 1024), '15.5 MB');
});
