import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { CertificateNotice, Expectations, RequestSummary } from "./MonitorDetail";

const now = new Date("2026-12-20T12:00:00Z");

describe("CertificateNotice", () => {
  it("shows nothing without an expiry", () => {
    const { container } = render(<CertificateNotice expiresAt={undefined} thresholdDays={14} now={now} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows a distant expiry without highlighting it", () => {
    render(<CertificateNotice expiresAt="2027-03-01T00:00:00Z" thresholdDays={14} now={now} />);
    const notice = screen.getByRole("status");
    expect(notice).toHaveTextContent(/Certificate expires .* \(in 70 days\)/);
    expect(notice).not.toHaveClass("expiring");
  });

  it("highlights an expiry within the threshold", () => {
    render(<CertificateNotice expiresAt="2026-12-29T13:00:00Z" thresholdDays={14} now={now} />);
    const notice = screen.getByRole("status");
    expect(notice).toHaveTextContent("(in 9 days)");
    expect(notice).toHaveClass("expiring");
  });

  it("does not highlight when the warning is off", () => {
    render(<CertificateNotice expiresAt="2026-12-21T00:00:00Z" thresholdDays={0} now={now} />);
    const notice = screen.getByRole("status");
    expect(notice).toHaveTextContent("(in less than a day)");
    expect(notice).not.toHaveClass("expiring");
  });

  it("says when the certificate has expired", () => {
    render(<CertificateNotice expiresAt="2026-12-19T00:00:00Z" thresholdDays={14} now={now} />);
    expect(screen.getByRole("status")).toHaveTextContent(/^Certificate expired /);
  });
});

describe("Expectations", () => {
  it("shows nothing for the default", () => {
    const { container } = render(<Expectations codes={[]} bodyContains={null} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows codes and body text", () => {
    render(<Expectations codes={[200, 204]} bodyContains={'"status":"ok"'} />);
    expect(screen.getByText(/Expects/)).toHaveTextContent('Expects 200, 204 with "status":"ok" in the body');
  });

  it("shows a body check on the default codes", () => {
    render(<Expectations codes={[]} bodyContains="ok" />);
    expect(screen.getByText(/Expects/)).toHaveTextContent("Expects any 2xx or 3xx with ok in the body");
  });
});

describe("RequestSummary", () => {
  it("shows nothing for a plain GET", () => {
    const { container } = render(<RequestSummary method="GET" headers={[]} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("shows the method and header names", () => {
    render(<RequestSummary method="HEAD" headers={["Authorization", "X-Tenant"]} />);
    expect(screen.getByText(/Sends/)).toHaveTextContent("Sends HEAD with Authorization, X-Tenant");
  });
});
