import { createRoot } from "react-dom/client";
import { useState } from "react";
import { Container, Typography, Slider } from "@mui/material";
import { LineChart, Line, XAxis, YAxis, Tooltip } from "recharts";
import { signal, summarise, revision } from "./data";

const source = signal(4096, 512);
function Monitor() {
  const [width, setWidth] = useState(32);
  return (
    <Container>
      <Typography variant="h4">Signal monitor · {revision}</Typography>
      <Typography>Samples per window — {width}</Typography>
      <Slider
        aria-label="Window"
        min={8}
        max={256}
        value={width}
        onChange={(_, value) => setWidth(Number(value))}
      />
      <LineChart width={900} height={360} data={summarise(source, width)}>
        <XAxis dataKey="bin" />
        <YAxis />
        <Tooltip />
        <Line dataKey="average" dot={false} stroke="#147d92" />
        <Line dataKey="spread" dot={false} stroke="#d56126" />
      </LineChart>
    </Container>
  );
}

createRoot(document.getElementById("root")!).render(<Monitor />);
