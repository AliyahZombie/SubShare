import { describe, expect, it } from "vitest"
import { subDays } from "date-fns"
import { money, spending, byteSize, errorText } from "./format"
import type { Entry } from "@/types"

describe("currency and ledger display", () => {
  it("preserves each nanounit at the int64 limits", () => {
    expect(money(undefined)).toBe("—")
    expect(money("0")).toBe("¥0.00")
    expect(money("1", "USD", true)).toBe("+$0.000000001")
    expect(money("9223372036854775807")).toBe("¥9,223,372,036.854775807")
    expect(money("-9223372036854775808")).toBe("−¥9,223,372,036.854775808")
    expect(money("100000000000", "USD")).toBe("$100.00")
  })
  it("combines settlements and refunds by local day, excluding top ups and older days", () => {
    const now = new Date(2026, 2, 11, 15, 10)
    const item = (age: number, delta: string, reason = "billing:request"): Entry => ({
      id: "1",
      currency: "USD",
      created_at: Math.floor(+subDays(now, age) / 1000),
      delta_nanos: delta,
      version: "2",
      before_nanos: "0",
      after_nanos: "1",
      reason,
    })
    const rows = [
      item(0, "-9223372036854775807"),
      item(0, "9223372036854775799"),
      item(1, "1000", "manual"),
      item(6, "-11"),
      item(7, "-300"),
    ]
    const { series, total } = spending(rows, 7, now)
    expect(series).toHaveLength(7)
    expect(series[0].total).toBe(11n)
    expect(series[6].total).toBe(8n)
    expect(total).toBe(19n)
    expect(spending(rows, 30, now).total).toBe(319n)
  })
})
it("renders known user-facing errors without returning raw server text", () => {
  expect(errorText(new Error("unauthorized: private detail"))).toBe("服务器已拒绝密钥，请重新登录")
  expect(errorText(new Error("private detail"))).toBe("无法完成操作")
  expect(errorText(new Error("server_response: HTTP 503 for /api/me"))).toBe("HTTP 503")
  expect(byteSize(2048)).toBe("2.0 KB")
})
