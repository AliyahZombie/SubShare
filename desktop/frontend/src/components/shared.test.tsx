import { afterEach, expect, it, vi } from "vitest"
import { cleanup, fireEvent, render, screen } from "@testing-library/react"
import "@testing-library/jest-dom/vitest"
import { Failure, Pager, Status } from "./shared"

afterEach(cleanup)
it("keeps page navigation within the current result set", () => {
  const change = vi.fn()
  const { rerender } = render(<Pager count={12} page={0} total={2} onChange={change} />)
  expect(screen.getByRole("button", { name: "上一页" })).toBeDisabled()
  fireEvent.click(screen.getByRole("button", { name: "下一页" }))
  expect(change).toHaveBeenCalledWith(1)
  rerender(<Pager count={12} page={1} total={2} onChange={change} />)
  expect(screen.getByRole("button", { name: "下一页" })).toBeDisabled()
})
it("makes request states and retry controls accessible", () => {
  const retry = vi.fn()
  render(
    <>
      <Status state="streaming" />
      <Failure error={new Error("keyring_locked: test")} retry={retry} />
    </>,
  )
  expect(screen.getByText("进行中")).toBeInTheDocument()
  expect(screen.getByRole("alert")).toHaveTextContent("无法访问系统密钥库")
  fireEvent.click(screen.getByRole("button", { name: "重试" }))
  expect(retry).toHaveBeenCalledOnce()
})
