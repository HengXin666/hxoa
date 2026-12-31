import * as React from "react";

/** The element the page scrolls in (the panel's <main>), for lists that only render the rows in view */
export const ScrollParent = React.createContext<React.RefObject<HTMLElement | null> | null>(null);
