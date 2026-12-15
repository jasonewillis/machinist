import React from "react";
import { Button } from "@/components/ui/button";
import { jobHref } from "./routes.js";

export function RetryAction({ ticket }) {
  return <Button asChild variant="outline" size="sm"><a href={jobHref(ticket.id)}>Review recovery</a></Button>;
}
