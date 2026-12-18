import { Link, Route, Routes } from "react-router-dom";
import { BrandMark } from "./icons";
import { CancelPage } from "./pages/CancelPage";
import { EventDetailPage } from "./pages/EventDetailPage";
import { EventsPage } from "./pages/EventsPage";

export function App() {
  return (
    <div className="app-shell">
      <header className="topbar-wrap">
        <nav className="topbar" aria-label="Primary">
          <Link to="/" className="brand">
            <BrandMark size={26} />
            <span>Seats</span>
          </Link>
          <span className="topbar-tag mono">EVENT SIGNUPS</span>
        </nav>
      </header>

      <main className="container">
        <Routes>
          <Route path="/" element={<EventsPage />} />
          <Route path="/events/:id" element={<EventDetailPage />} />
          <Route path="/cancel/:token" element={<CancelPage />} />
          <Route
            path="*"
            element={
              <div className="card narrow-wrap">
                <h1>Page not found</h1>
                <p className="muted">That link doesn't match any event or cancellation pass.</p>
                <Link to="/" className="btn btn-primary">
                  Browse events
                </Link>
              </div>
            }
          />
        </Routes>
      </main>
    </div>
  );
}
