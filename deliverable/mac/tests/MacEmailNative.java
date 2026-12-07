package io.most.shared;

import java.awt.Color;
import java.awt.Point;
import java.awt.Robot;
import java.awt.Window;
import java.io.ByteArrayInputStream;
import java.nio.file.Path;
import javax.imageio.ImageIO;
import javax.swing.JFrame;
import javax.swing.JLabel;
import javax.swing.JLayeredPane;
import javax.swing.ImageIcon;
import javax.swing.JPanel;
import javax.swing.SwingUtilities;
import javax.swing.Timer;

/** Verifies the actual AppKit/AWT layering and snapshot swap on a graphical Mac session. */
public final class MacEmailNative {
    private native long create(String document, boolean allowRemote, boolean inlinePreview);
    private native void close(long handle);
    private native boolean attach(long handle, Window window, String jawt);
    private native boolean place(long handle, int x, int y, int width, int height, boolean visible);
    private native boolean capture(long handle, int width, int height, int scroll, int pixels);
    private native byte[] takeImage(long handle, int[] dimensions);

    private void verify(Robot robot) {
        var frame = new JFrame("mux HTML email smoke");
        frame.setAlwaysOnTop(true);
        frame.setSize(380, 280);
        frame.setLocationRelativeTo(null);
        var layers = new JLayeredPane();
        var fallback = new JLabel();
        fallback.setBounds(20, 20, 300, 200);
        layers.add(fallback, JLayeredPane.DEFAULT_LAYER);
        var menu = new JPanel();
        menu.setBackground(Color.RED);
        menu.setBounds(70, 50, 120, 60);
        menu.setVisible(false);
        layers.add(menu, JLayeredPane.POPUP_LAYER);
        frame.setContentPane(layers);
        frame.setVisible(true);
        frame.toFront();

        String document = "<body style='background:#00ff00'><h1>HTML email</h1>"
                + "<script>document.body.style.background='black'</script>";
        long handle = create(document, false, true);
        String jawt = Path.of(System.getProperty("java.home"), "lib", "libjawt.dylib").toString();
        require(attach(handle, frame, jawt), "Attach WKWebView");
        var dimensions = new int[3];
        var stage = new int[1];
        new Timer(250, event -> {
            try {
                Point origin = layers.getLocationOnScreen();
                Color center = robot.getPixelColor(origin.x + 110, origin.y + 85);
                Color outsideMenu = robot.getPixelColor(origin.x + 275, origin.y + 145);
                switch (stage[0]) {
                    case 0 -> {
                        if (!capture(handle, 300, 200, 0, 300)) return;
                    }
                    case 1 -> {
                        byte[] image = takeImage(handle, dimensions);
                        if (image == null) return;
                        require(dimensions[0] == 300 && dimensions[1] > 0, "Measure fitted HTML");
                        require(place(handle, 20, 20, 300, 200, true), "Show live WKWebView");
                        fallback.setIcon(new ImageIcon(ImageIO.read(new ByteArrayInputStream(image))));
                        fallback.setVisible(false);
                    }
                    case 2 -> {
                        require(green(outsideMenu), "Paint live HTML with page JavaScript disabled");
                        fallback.setVisible(true);
                        place(handle, 0, 0, 0, 0, false);
                        menu.setVisible(true);
                    }
                    case 3 -> {
                        require(center.getRed() > 200 && center.getGreen() < 40, "Paint menu above HTML");
                        require(green(outsideMenu), "Keep the HTML snapshot visible under the menu");
                        menu.setVisible(false);
                        require(place(handle, 20, 20, 300, 200, true), "Restore live WKWebView");
                        fallback.setVisible(false);
                    }
                    default -> {
                        require(green(outsideMenu), "Paint restored live HTML");
                        close(handle);
                        frame.dispose();
                        System.out.println("Live HTML, menu over snapshot, and restored live HTML verified.");
                        System.exit(0);
                    }
                }
                stage[0]++;
            } catch (Exception | AssertionError failure) {
                failure.printStackTrace();
                System.exit(1);
            }
        }).start();
    }

    private static boolean green(Color color) {
        return color.getGreen() > 200 && color.getRed() < 40;
    }

    private static void require(boolean condition, String check) {
        if (!condition) throw new AssertionError(check);
    }

    public static void main(String[] args) throws Exception {
        System.load(args[0]);
        Robot robot = new Robot();
        SwingUtilities.invokeAndWait(() -> new MacEmailNative().verify(robot));
        Thread.sleep(12_000);
        System.err.println("Timed out waiting for WebKit or display");
        System.exit(7);
    }
}
