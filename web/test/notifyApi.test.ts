import { beforeEach, expect, test, vi } from "vitest";
import { request } from "@/api/client";
import { postAddNotify, postTestNotify } from "@/api/notify";

vi.mock("@/api/client", () => ({ request: vi.fn().mockResolvedValue({ code: 200 }) }));
beforeEach(() => vi.mocked(request).mockClear());

test("notification testing uses the test route without changing the editable draft", async () => {
  const draft = { enable: 1, method: 2, remark: "test", params: '{"url":"https://example.invalid"}' };
  await postTestNotify(draft);
  const sent = vi.mocked(request).mock.calls[0][0];
  expect(sent.method).toBe("post");
  expect(sent.data.notify).not.toHaveProperty("enable");
  expect(sent.data.notify.params).toBe(draft.params);
  expect(draft.enable).toBe(1);
  await postAddNotify(draft);
  expect(vi.mocked(request).mock.calls[1][0].data.notify.enable).toBe(1);
});
