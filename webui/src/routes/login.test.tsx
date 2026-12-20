import { render, screen, waitFor } from "@testing-library/react"
import { userEvent } from "@testing-library/user-event"
import { MemoryRouter, Route, Routes } from "react-router-dom"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import LoginPage from "@/routes/login"

type FetchArgs = [input: string, init?: RequestInit]

const fetchMock = vi.fn<(...args: FetchArgs) => Promise<Response>>()

function jsonResponse(body: unknown, status = 200, headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json", ...headers },
  })
}

function renderLogin() {
  return render(
    <MemoryRouter initialEntries={["/login"]}>
      <Routes>
        <Route path="/login" element={<LoginPage />} />
        <Route path="/" element={<div>home page</div>} />
      </Routes>
    </MemoryRouter>
  )
}

async function submitToken(token: string) {
  const user = userEvent.setup()
  renderLogin()
  await user.type(screen.getByLabelText("访问令牌"), token)
  await user.click(screen.getByRole("button", { name: "登录" }))
  return user
}

beforeEach(async () => {
  fetchMock.mockReset()
  vi.stubGlobal("fetch", fetchMock)
  const i18n = (await import("@/i18n")).default
  await i18n.changeLanguage("zh-CN")
})

afterEach(() => {
  vi.unstubAllGlobals()
  localStorage.clear()
})

describe("登录页预校验", () => {
  it("先用专用头请求 /api/version，200 后才写入 localStorage 并进入首页", async () => {
    fetchMock.mockResolvedValue(jsonResponse({ code: 200, message: "success", data: "dev" }))

    await submitToken("token-123")

    await waitFor(() => expect(localStorage.getItem("authToken")).toBe("token-123"))
    expect(await screen.findByText("home page")).toBeInTheDocument()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    const [url, init] = fetchMock.mock.calls[0]
    expect(url).toBe("/api/version")
    const headers = init?.headers as Record<string, string>
    expect(headers["X-LLMIO-Admin-Token"]).toBe("token-123")
    expect(headers["Authorization"]).toBeUndefined()
  })

  it("401 时提示令牌无效且不写入 localStorage", async () => {
    fetchMock.mockResolvedValue(jsonResponse({ code: 401, message: "Invalid token" }, 401))

    await submitToken("bad-token")

    expect(await screen.findByRole("alert")).toHaveTextContent("访问令牌无效")
    expect(localStorage.getItem("authToken")).toBeNull()
    expect(screen.queryByText("home page")).not.toBeInTheDocument()
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it("429 时显示需要等待的秒数", async () => {
    fetchMock.mockResolvedValue(
      jsonResponse({ code: 429, message: "Too many failed authentication attempts, retry later" }, 429, {
        "Retry-After": "45",
      })
    )

    await submitToken("bad-token")

    expect(await screen.findByRole("alert")).toHaveTextContent("失败次数过多，请在 45 秒后重试")
    expect(localStorage.getItem("authToken")).toBeNull()
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it("429 缺少 Retry-After 时给出兜底提示", async () => {
    fetchMock.mockResolvedValue(jsonResponse({ code: 429, message: "rate limited" }, 429))

    await submitToken("bad-token")

    expect(await screen.findByRole("alert")).toHaveTextContent("失败次数过多，请稍后重试")
    expect(localStorage.getItem("authToken")).toBeNull()
  })

  it("服务异常时提示登录失败且不写入 localStorage", async () => {
    fetchMock.mockResolvedValue(jsonResponse({ code: 500, message: "boom" }, 500))

    await submitToken("token-123")

    expect(await screen.findByRole("alert")).toHaveTextContent("登录失败，请检查服务后重试")
    expect(localStorage.getItem("authToken")).toBeNull()
  })

  it("网络异常时提示登录失败且不写入 localStorage", async () => {
    fetchMock.mockRejectedValue(new Error("network"))

    await submitToken("token-123")

    expect(await screen.findByRole("alert")).toHaveTextContent("登录失败，请检查服务后重试")
    expect(localStorage.getItem("authToken")).toBeNull()
  })

  it("HTTP 200 但信封业务码不是 200 时不写入 localStorage", async () => {
    fetchMock.mockResolvedValue(jsonResponse({ code: 500, message: "unexpected" }))

    await submitToken("token-123")

    expect(await screen.findByRole("alert")).toHaveTextContent("登录失败，请检查服务后重试")
    expect(localStorage.getItem("authToken")).toBeNull()
  })

  it("提交过程中重复点击只产生一次失败计数请求", async () => {
    let resolveFetch!: (response: Response) => void
    fetchMock.mockReturnValue(
      new Promise<Response>((resolve) => {
        resolveFetch = resolve
      })
    )
    const user = userEvent.setup()
    renderLogin()
    await user.type(screen.getByLabelText("访问令牌"), "bad-token")
    const button = screen.getByRole("button", { name: "登录" })
    await user.click(button)
    await user.click(button)

    expect(fetchMock).toHaveBeenCalledTimes(1)
    resolveFetch(jsonResponse({ code: 401, message: "Invalid token" }, 401))
    expect(await screen.findByRole("alert")).toHaveTextContent("访问令牌无效")
  })
})
