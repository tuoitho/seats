import { Link, Route, Routes } from "react-router-dom";
import { CancelPage } from "./pages/CancelPage";
import { EventDetailPage } from "./pages/EventDetailPage";
import { EventsPage } from "./pages/EventsPage";

export function App() {
  return (
    <>
      <nav className="topbar">
        <Link to="/" className="brand">
          Seats
        </Link>
      </nav>
      <main className="container">
        <Routes>
          <Route path="/" element={<EventsPage />} />
          <Route path="/events/:id" element={<EventDetailPage />} />
          <Route path="/cancel/:token" element={<CancelPage />} />
          <Route
            path="*"
            element={
              <p>
                Page not found. <Link to="/">Go to events</Link>
              </p>
            }
          />
        </Routes>
      </main>
    </>
  );
}
