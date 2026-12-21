import { act, renderHook } from "@testing-library/react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import type { FetchEventSourceInit } from "@microsoft/fetch-event-source"

const fetchEventSourceMock = vi.hoisted(() => vi.fn())

vi.mock("@microsoft/fetch-event-source", () => ({
  fetchEventSource: fetchEventSourceMock,
}))

import { useModelProviderTesting } from "@/routes/model-providers/use-model-provider-testing"

type FetchEventSourceCall = [input: string, init: FetchEventSourceInit]

beforeEach(() => {
  fetchEventSourceMock.mockReset()
  localStorage.clear()
})

afterEach(() => {
  vi.restoreAllMocks()
})

function setupReactTest() {
  const { result } = renderHook(() => useModelProviderTesting())
  act(() => {
    result.current.openTestDialog(7)
    result.current.setTestType("react")
  })
  return result
}

describe("useModelProviderTesting · SSE 测试", () => {
  it("SSE 请求携带专用头且不发送 Authorization", async () => {
    localStorage.setItem("authToken", "sse-token")
    fetchEventSourceMock.mockResolvedValue(undefined)
    const result = setupReactTest()

    await act(async () => {
      await result.current.executeTest()
    })

    expect(fetchEventSourceMock).toHaveBeenCalledTimes(1)
    const [url, init] = fetchEventSourceMock.mock.calls[0] as FetchEventSourceCall
    expect(url).toBe("/api/test/react/7")
    expect(init.method).toBe("GET")
    expect(init.headers).toEqual({ "X-LLMIO-Admin-Token": "sse-token" })
    expect((init.headers as Record<string, string>).Authorization).toBeUndefined()
  })

  it("无令牌时 SSE 请求不携带鉴权头", async () => {
    fetchEventSourceMock.mockResolvedValue(undefined)
    const result = setupReactTest()

    await act(async () => {
      await result.current.executeTest()
    })

    const [, init] = fetchEventSourceMock.mock.calls[0] as FetchEventSourceCall
    expect(init.headers).toEqual({})
  })

  it("onopen 收到 429 时显示等待秒数", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {})
    localStorage.setItem("authToken", "sse-token")
    fetchEventSourceMock.mockImplementation(async (_input: string, init: FetchEventSourceInit) => {
      await init.onopen?.(new Response("", { status: 429, headers: { "Retry-After": "12" } }))
    })
    const result = setupReactTest()

    await act(async () => {
      await result.current.executeTest()
    })

    expect(result.current.reactTestResult.loading).toBe(false)
    expect(result.current.reactTestResult.success).toBe(false)
    expect(result.current.reactTestResult.error).toBe("请求过于频繁，请在 12 秒后重试")
  })

  it("onopen 收到 429 且无 Retry-After 时给出兜底提示", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {})
    localStorage.setItem("authToken", "sse-token")
    fetchEventSourceMock.mockImplementation(async (_input: string, init: FetchEventSourceInit) => {
      await init.onopen?.(new Response("", { status: 429 }))
    })
    const result = setupReactTest()

    await act(async () => {
      await result.current.executeTest()
    })

    expect(result.current.reactTestResult.error).toBe("请求过于频繁，请稍后重试")
  })

  it("onopen 收到 200 SSE 时不设置错误", async () => {
    localStorage.setItem("authToken", "sse-token")
    fetchEventSourceMock.mockImplementation(async (_input: string, init: FetchEventSourceInit) => {
      await init.onopen?.(
        new Response("", { status: 200, headers: { "Content-Type": "text/event-stream" } })
      )
    })
    const result = setupReactTest()

    await act(async () => {
      await result.current.executeTest()
    })

    expect(result.current.reactTestResult.error).toBeNull()
  })

  it("onopen 收到 401 时跳转登录页并报错", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {})
    const originalLocation = window.location
    Object.defineProperty(window, "location", {
      configurable: true,
      value: { ...originalLocation, href: "/model-providers" },
    })
    try {
      localStorage.setItem("authToken", "expired-token")
      fetchEventSourceMock.mockImplementation(async (_input: string, init: FetchEventSourceInit) => {
        await init.onopen?.(new Response("", { status: 401 }))
      })
      const result = setupReactTest()

      await act(async () => {
        await result.current.executeTest()
      })

      expect(window.location.href).toBe("/login")
      expect(result.current.reactTestResult.loading).toBe(false)
      expect(result.current.reactTestResult.success).toBe(false)
      expect(result.current.reactTestResult.error).toBe("Unauthorized")
    } finally {
      Object.defineProperty(window, "location", {
        configurable: true,
        value: originalLocation,
      })
    }
  })

  it("onopen 收到 500 或非 SSE 响应时设置错误而非静默吞掉", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {})
    localStorage.setItem("authToken", "sse-token")

    fetchEventSourceMock.mockImplementationOnce(async (_input: string, init: FetchEventSourceInit) => {
      await init.onopen?.(new Response("boom", { status: 500, headers: { "Content-Type": "application/json" } }))
    })
    const result = setupReactTest()
    await act(async () => {
      await result.current.executeTest()
    })
    expect(result.current.reactTestResult.loading).toBe(false)
    expect(result.current.reactTestResult.success).toBe(false)
    expect(result.current.reactTestResult.error).toBe("测试失败: HTTP 500")

    fetchEventSourceMock.mockImplementationOnce(async (_input: string, init: FetchEventSourceInit) => {
      await init.onopen?.(new Response("<html>error</html>", { status: 200, headers: { "Content-Type": "text/html" } }))
    })
    await act(async () => {
      await result.current.executeTest()
    })
    expect(result.current.reactTestResult.loading).toBe(false)
    expect(result.current.reactTestResult.success).toBe(false)
    expect(result.current.reactTestResult.error).toBe("测试失败: HTTP 200")
  })
})
