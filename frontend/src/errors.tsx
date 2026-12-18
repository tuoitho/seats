import { ApiError } from "./api/client";
import { AlertCircleIcon } from "./icons";

export function errorMessage(err: unknown): string {
  if (err instanceof ApiError) return err.message;
  return "Could not reach the server. Please try again.";
}

export function fieldErrors(err: unknown): Record<string, string> {
  return err instanceof ApiError ? err.fields : {};
}

export function FieldError({ message }: { message?: string }) {
  return message ? (
    <span className="field-error" role="alert">
      {message}
    </span>
  ) : null;
}

export function Alert({ error }: { error: unknown }) {
  if (!error) return null;
  return (
    <div className="alert" role="alert">
      <AlertCircleIcon size={17} className="alert-icon" />
      <span>{errorMessage(error)}</span>
    </div>
  );
}
